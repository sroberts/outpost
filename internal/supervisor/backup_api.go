package supervisor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/size"
	"github.com/sroberts/outpost/internal/state"
	"github.com/sroberts/outpost/internal/version"
)

// Backup and restore run on the reconcile-loop goroutine like every other API
// call, which is what makes "stop, archive, restart" safe: no tick can start
// the service back up while its storage is being read or replaced (§10).

// Backup stops a service, archives its storage, and restarts it if it was
// running. A service the user had already stopped stays stopped.
func (s *Supervisor) Backup(ctx context.Context, name string) (backup.Archive, error) {
	if name == manifest.OutpostArchiveName {
		return s.backupOutpost(ctx)
	}
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		svc, ok := s.desired[name]
		if !ok {
			return nil, fmt.Errorf("no such service %q", name)
		}
		if s.backupDir == "" {
			return nil, fmt.Errorf("no backup directory configured")
		}

		wasRunning := s.suspend(ctx, name)
		defer s.resume(ctx, name, wasRunning)

		// One timestamp for both the filename and what we report, so a backup
		// taken across a second boundary is still findable afterwards.
		now := time.Now()
		archive := backup.Archive{
			Service:   name,
			Timestamp: now.UTC().Format(backup.TimestampFormat),
		}
		archive.Path = backup.ArchivePath(s.backupDir, name, now)

		if _, err := backup.CreateWithSidecar(svc.ExpandStorage(), archive.Path, s.backupMeta(svc, now)); err != nil {
			s.event(name, state.EventError, fmt.Sprintf("backup failed: %v", err))
			return nil, err
		}
		s.forgetBackups(name)
		s.event(name, state.EventBackup, "backed up to "+archive.Path)
		s.lg("service", name, "action", "backup", "path", archive.Path).Infof("backed up %s to %s", name, archive.Path)
		if s.retention != nil {
			// After the backup, never before. A prune that fails is only
			// reported, which prune itself does: the backup it follows is good.
			_, _ = s.prune(name, *s.retention, false)
		}

		// Report the archive as it landed on disk.
		return backup.Find(s.backupDir, name, archive.Timestamp)
	})
	if err != nil {
		return backup.Archive{}, err
	}
	return v.(backup.Archive), nil
}

// backupOutpost archives the daemon's own data as backups/_outpost. Nothing
// is stopped: OutpostFiles copies the databases with VACUUM INTO, which is
// consistent while they're open. It prunes by OutpostPolicy, not the apps'.
func (s *Supervisor) backupOutpost(ctx context.Context) (backup.Archive, error) {
	name := manifest.OutpostArchiveName
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if s.backupDir == "" {
			return nil, fmt.Errorf("no backup directory configured")
		}
		if s.outpostFiles == nil {
			return nil, fmt.Errorf("this daemon can't back up its own data")
		}
		if err := os.MkdirAll(s.backupDir, 0o700); err != nil {
			return nil, err
		}
		// Staged beside the archives, so the copies never leave the disk
		// they'll be archived on, and owner-only, as they hold keys.
		staging, err := os.MkdirTemp(s.backupDir, ".outpost-staging-*")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(staging)

		now := time.Now()
		path := backup.ArchivePath(s.backupDir, name, now)
		fail := func(err error) (any, error) {
			s.event("", state.EventError, fmt.Sprintf("backing up Outpost's own data failed: %v", err))
			s.lg("action", "backup", "service", name).Errorf("backing up Outpost's own data: %v", err)
			return nil, err
		}
		if err := s.outpostFiles(staging); err != nil {
			return fail(err)
		}
		meta := backup.Meta{Outpost: version.Get().Version, Service: name, Created: now}
		if _, err := backup.CreateWithSidecar(staging, path, meta); err != nil {
			return fail(err)
		}
		s.event("", state.EventBackup, "backed up Outpost's own data to "+path)
		s.lg("action", "backup", "service", name, "path", path).Infof("backed up Outpost's own data to %s", path)
		_, _ = s.prune(name, backup.OutpostPolicy, false) // prune reports its own failure; the backup is good
		return backup.Find(s.backupDir, name, now.UTC().Format(backup.TimestampFormat))
	})
	if err != nil {
		return backup.Archive{}, err
	}
	return v.(backup.Archive), nil
}

// Restore stops a service, replaces its storage from an archive, and restarts
// it if it was running. An empty timestamp restores the most recent backup.
func (s *Supervisor) Restore(ctx context.Context, name, timestamp string) (backup.Archive, error) {
	if name == manifest.OutpostArchiveName {
		// The daemon has its databases open; replacing them under it would
		// corrupt them. The CLI does this with the daemon stopped.
		return backup.Archive{}, errors.New("the daemon can't restore its own data while it runs: stop it, then run `outpost restore --outpost`")
	}
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		svc, ok := s.desired[name]
		if !ok {
			return nil, fmt.Errorf("no such service %q", name)
		}
		if s.backupDir == "" {
			return nil, fmt.Errorf("no backup directory configured")
		}

		archive, err := backup.Find(s.backupDir, name, timestamp)
		if err != nil {
			return nil, err
		}
		// Before stopping anything: a damaged archive is refused with the app
		// still running on the data it has.
		note, err := backup.CheckBeforeRestore(archive)
		if err != nil {
			s.event(name, state.EventError, "restore refused: "+err.Error())
			return nil, err
		}
		if note != "" {
			s.lg("service", name, "action", "restore").Warnf("restoring %s from %s: %s", name, archive.Path, note)
		}

		wasRunning := s.suspend(ctx, name)
		defer s.resume(ctx, name, wasRunning)

		if err := backup.Extract(archive.Path, svc.ExpandStorage()); err != nil {
			s.event(name, state.EventError, fmt.Sprintf("restore failed: %v", err))
			return nil, err
		}
		s.event(name, state.EventRestore, "restored from "+archive.Path)
		s.lg("service", name, "action", "restore", "path", archive.Path).Infof("restored %s from %s", name, archive.Path)
		return archive, nil
	})
	if err != nil {
		return backup.Archive{}, err
	}
	return v.(backup.Archive), nil
}

// RestoreTo unpacks one of a service's archives into dir, which must be
// absolute and empty or not yet there, without stopping or touching the
// service: a test restore, or a way to fetch one file back. An empty
// timestamp takes the newest. It works for a service that's no longer
// declared, and for the daemon's own archives, as long as they're on disk.
//
// Only finding the archive runs on the loop: unpacking gigabytes there would
// hold up every other call. The note is CheckBeforeRestore's, for an archive
// that couldn't be checked first.
func (s *Supervisor) RestoreTo(ctx context.Context, name, timestamp, dir string) (archive backup.Archive, note string, err error) {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return backup.Archive{}, "", fmt.Errorf("%q isn't a service name", name)
	}
	if !filepath.IsAbs(dir) {
		return backup.Archive{}, "", fmt.Errorf("restore to %q: the directory must be an absolute path", dir)
	}
	dir = filepath.Clean(dir)
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if s.backupDir == "" {
			return nil, fmt.Errorf("no backup directory configured")
		}
		// "Without touching the app" has to hold for any app, and for the
		// backups themselves, so dir can't be inside any of them.
		inside := map[string]string{"the backups directory": s.backupDir}
		for _, svc := range s.servicesLocked() {
			inside[svc.Name+"'s storage"] = svc.ExpandStorage()
		}
		for what, root := range inside {
			if within(dir, root) || within(root, dir) {
				return nil, fmt.Errorf("restore to %s: that's %s, or holds it; pick a directory of its own", dir, what)
			}
		}
		return backup.Find(s.backupDir, name, timestamp)
	})
	if err != nil {
		return backup.Archive{}, "", err
	}
	archive = v.(backup.Archive)

	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return backup.Archive{}, "", fmt.Errorf("restore to %s: it isn't empty; pick an empty directory or a new one", dir)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return backup.Archive{}, "", fmt.Errorf("restore to %s: %w", dir, err)
	}
	if note, err = backup.CheckBeforeRestore(archive); err != nil {
		return backup.Archive{}, "", err
	}
	if err := backup.Extract(archive.Path, dir); err != nil {
		return backup.Archive{}, "", err
	}
	s.lg("service", name, "action", "restore-to", "path", archive.Path, "dir", dir).Infof("unpacked %s's backup %s into %s", name, archive.Timestamp, dir)
	return archive, note, nil
}

// within reports whether path is root or inside it, by path alone.
func within(path, root string) bool {
	root = filepath.Clean(root)
	rel, err := filepath.Rel(root, filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ListBackups reports a service's archives, newest first.
func (s *Supervisor) ListBackups(ctx context.Context, name string) ([]backup.Archive, error) {
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if s.backupDir == "" {
			return nil, fmt.Errorf("no backup directory configured")
		}
		return backup.List(s.backupDir, name)
	})
	if err != nil {
		return nil, err
	}
	return v.([]backup.Archive), nil
}

// BackupAll backs up every declared service, continuing past failures so one
// broken service does not skip the rest.
func (s *Supervisor) BackupAll(ctx context.Context) ([]backup.Archive, error) {
	// Fetch the service list through the loop, then back each one up in turn;
	// reading s.desired directly here would race the reconcile loop.
	names, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		svcs := s.servicesLocked()
		out := make([]string, 0, len(svcs)+1)
		for _, svc := range svcs {
			out = append(out, svc.Name)
		}
		if s.outpostFiles != nil {
			// Last, so its copy of the manifests is as of the end of the run.
			out = append(out, manifest.OutpostArchiveName)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}

	var (
		archives []backup.Archive
		failures []string
	)
	for _, name := range names.([]string) {
		archive, err := s.Backup(ctx, name)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		archives = append(archives, archive)
	}
	if len(failures) > 0 {
		return archives, fmt.Errorf("%d backup(s) failed: %v", len(failures), failures)
	}
	return archives, nil
}

// PruneBackups removes the archives policy doesn't keep, for one service or,
// with name empty, for every declared one. With dryRun it removes nothing and
// reports what it would. It runs on the loop, so it can't remove an archive a
// backup is writing or a restore is reading.
func (s *Supervisor) PruneBackups(ctx context.Context, name string, policy backup.Policy, dryRun bool) ([]backup.Pruned, error) {
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if s.backupDir == "" {
			return nil, fmt.Errorf("no backup directory configured")
		}
		names, err := s.backupNames(name)
		if err != nil {
			return nil, err
		}
		var (
			out      []backup.Pruned
			failures []string
		)
		for _, n := range names {
			pol := policy
			if n == manifest.OutpostArchiveName {
				pol = backup.OutpostPolicy
			}
			p, err := s.prune(n, pol, dryRun)
			out = append(out, p)
			if err != nil {
				failures = append(failures, err.Error())
			}
		}
		if len(failures) > 0 {
			return out, fmt.Errorf("%s", strings.Join(failures, "; "))
		}
		return out, nil
	})
	pruned, _ := v.([]backup.Pruned) // nil when submit itself failed
	return pruned, err
}

// backupSeenFor is how long a backup summary is trusted before the directory
// is read again: a backup made through the daemon is seen at once, one made
// or removed by hand within this.
const backupSeenFor = time.Minute

// addBackups fills in st's last backup and whether it looks overdue.
// Reconcile-loop goroutine only.
func (s *Supervisor) addBackups(st *ServiceStatus) {
	if s.backupDir == "" {
		return
	}
	now := time.Now()
	if s.backupSeen == nil || now.Sub(s.backupSeenAt) > backupSeenFor {
		s.backupSeen, s.backupSeenAt = map[string]backup.Summary{}, now
		s.schedEvery, s.schedService = 0, ""
		if s.backupSched != nil {
			s.schedEvery, s.schedService = s.backupSched()
		}
	}
	sum, ok := s.backupSeen[st.Name]
	if !ok {
		var err error
		if sum, err = backup.Summarize(s.backupDir, st.Name); err != nil {
			return
		}
		s.backupSeen[st.Name] = sum
	}
	st.LastBackup, st.LastBackupSize = sum.Newest, sum.NewestSize
	st.Backups, st.BackupsSize = sum.Count, sum.Total
	st.BackupOverdue = overdue(sum.Newest, now, s.schedEvery, s.schedService, st.Name)
}

// overdue is BackupOverdue: why a scheduled service's backups look like
// they aren't happening, or "".
func overdue(last, now time.Time, every time.Duration, scheduled, name string) string {
	if every <= 0 || (scheduled != "" && scheduled != name) {
		return ""
	}
	if last.IsZero() {
		return "never backed up, though backups are scheduled"
	}
	if age := now.Sub(last); age > 2*every {
		return fmt.Sprintf("last backed up %s ago, though backups are scheduled %s", roughAge(age), cadenceWords(every))
	}
	return ""
}

func cadenceWords(every time.Duration) string {
	switch {
	case every <= time.Hour:
		return "hourly"
	case every <= 24*time.Hour:
		return "daily"
	default:
		return "weekly"
	}
}

// roughAge is an age in the largest whole unit: "3 days", "5 hours".
func roughAge(d time.Duration) string {
	unit := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	switch {
	case d >= 48*time.Hour:
		return unit(int(d/(24*time.Hour)), "day")
	case d >= 2*time.Hour:
		return unit(int(d/time.Hour), "hour")
	default:
		return unit(max(int(d/time.Minute), 1), "minute")
	}
}

// forgetBackups drops name's cached summary after its archives change.
// Reconcile-loop goroutine only.
func (s *Supervisor) forgetBackups(name string) {
	delete(s.backupSeen, name)
}

// feedSubject is the service an activity-feed entry about name's backups is
// filed under: the daemon's own data is no app's, so it goes under none, as
// an apply does.
func feedSubject(name string) string {
	if name == manifest.OutpostArchiveName {
		return ""
	}
	return name
}

// backupNames is whose backups a prune or verify covers: the one named, or
// every declared service and the daemon's own. Reconcile-loop goroutine only.
func (s *Supervisor) backupNames(name string) ([]string, error) {
	if name == manifest.OutpostArchiveName {
		return []string{name}, nil
	}
	if name != "" {
		if _, ok := s.desired[name]; !ok {
			return nil, fmt.Errorf("no such service %q", name)
		}
		return []string{name}, nil
	}
	var names []string
	for _, svc := range s.servicesLocked() {
		names = append(names, svc.Name)
	}
	// Archives of the daemon's data are covered when there are any, even if
	// this daemon wasn't given OutpostFiles: they're still on disk.
	if as, err := backup.List(s.backupDir, manifest.OutpostArchiveName); err == nil && len(as) > 0 || s.outpostFiles != nil {
		names = append(names, manifest.OutpostArchiveName)
	}
	return names, nil
}

// prune applies policy to one service's archives and records what went.
// Reconcile-loop goroutine only.
func (s *Supervisor) prune(name string, policy backup.Policy, dryRun bool) (backup.Pruned, error) {
	p, err := backup.Prune(s.backupDir, name, policy, dryRun)
	if !dryRun {
		s.forgetBackups(name)
	}
	if err != nil {
		s.event(feedSubject(name), state.EventError, "pruning backups: "+err.Error())
		s.lg("service", name, "action", "prune").Warnf("%s: %v", name, err)
	}
	if !dryRun && len(p.Removed) > 0 {
		msg := fmt.Sprintf("removed %d older backup(s), %s, keeping %d", len(p.Removed), size.Bytes(uint64(max(p.Freed, 0))), p.Kept)
		s.event(feedSubject(name), state.EventBackup, msg)
		s.lg("service", name, "action", "prune", "removed", len(p.Removed), "freed", p.Freed).Infof("%s: %s", name, msg)
	}
	return p, err
}

// backupMeta is what a backup's sidecar records about the app. Checksums that
// can't be taken are left out rather than failing the backup: they're for a
// later restore to compare against, not something the archive needs.
func (s *Supervisor) backupMeta(svc *manifest.Service, at time.Time) backup.Meta {
	m := backup.Meta{
		Outpost: version.Get().Version,
		Service: svc.Name,
		Release: svc.Release,
		Source:  svc.Source,
		Created: at,
	}
	if bin, err := exec.LookPath(svc.Binary); err == nil {
		m.BinarySHA256 = fileSHA256(bin)
	}
	if s.servicesDir != "" {
		m.ManifestSHA256 = fileSHA256(filepath.Join(s.servicesDir, svc.Name+".toml"))
	}
	return m
}

// fileSHA256 is a file's checksum in hex, or "" if it can't be read.
func fileSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// VerifyBackups reads back each archive of one service or, with name empty,
// of every declared one, and checks it against its sidecar. A damaged
// archive goes in the activity feed.
//
// Only listing runs on the loop. Reading gigabytes back there would hold up
// every other call for minutes, and nothing needs it: an archive is renamed
// into place whole, so one can't be seen half written, and one a prune takes
// away mid-check is simply left out.
func (s *Supervisor) VerifyBackups(ctx context.Context, name string) ([]backup.Verified, error) {
	v, err := s.submit(ctx, func(s *Supervisor) (any, error) {
		if s.backupDir == "" {
			return nil, fmt.Errorf("no backup directory configured")
		}
		names, err := s.backupNames(name)
		if err != nil {
			return nil, err
		}
		var all []backup.Archive
		for _, n := range names {
			as, err := backup.List(s.backupDir, n)
			if err != nil {
				return nil, err
			}
			all = append(all, as...)
		}
		return all, nil
	})
	if err != nil {
		return nil, err
	}
	var out []backup.Verified
	damaged := map[string]int{}
	for _, a := range v.([]backup.Archive) {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		r := backup.Verify(a)
		if r.Verdict == backup.VerdictDamaged {
			if _, err := os.Stat(a.Path); errors.Is(err, os.ErrNotExist) {
				continue // pruned while we looked
			}
			damaged[a.Service]++
			s.lg("service", a.Service, "action", "verify", "path", a.Path).Errorf("backup %s of %s is damaged: %s", a.Timestamp, a.Service, r.Detail)
		}
		out = append(out, r)
	}
	if len(damaged) > 0 {
		_, err := s.submit(ctx, func(s *Supervisor) (any, error) {
			for svc, n := range damaged {
				s.event(feedSubject(svc), state.EventError, fmt.Sprintf("%d backup(s) of %s failed verification: `outpost backup --verify %s` lists them", n, svc, svc))
			}
			return nil, nil
		})
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// suspend stops a running instance for the duration of a backup or restore,
// reporting whether it was running. Reconcile-loop goroutine only.
func (s *Supervisor) suspend(ctx context.Context, name string) bool {
	st, ok := s.tracked[name]
	if !ok || st.handle == nil {
		return false
	}
	s.stopInstance(ctx, st, "paused for backup")
	st.status = statusStopped
	s.persist(st)
	return true
}

// resume restarts a service suspended by suspend.
func (s *Supervisor) resume(ctx context.Context, name string, wasRunning bool) {
	if !wasRunning {
		return
	}
	st, ok := s.tracked[name]
	if !ok {
		return
	}
	// Clear any backoff: this stop was ours, not a crash.
	st.nextAttempt = time.Time{}
	st.healthFails = 0
	s.maybeStart(ctx, st)
}
