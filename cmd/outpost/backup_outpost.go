package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/tasks"
)

// The daemon's own data, as backups/_outpost archives it (docs/design/
// backup.md, "Scope"). Left out on purpose: state.db, a cache the manifests
// rebuild; bin/, which `outpost update` fetches again; the event bus;
// Tailscale state, a node identity two machines mustn't share; and logs.
var (
	// outpostDatabases are copied with VACUUM INTO, consistent while the
	// daemon has them open.
	outpostDatabases = []string{"auth.db", "secrets.db", "exposure.db", "ai.db", "push.db", "mail.db"}
	// outpostFiles are copied as they are.
	outpostFiles = []string{"secrets.key", "portal-theme.json"}
)

const outpostConfig = "config.toml"

// stageOutpost copies the daemon's own data from the home into dir, an empty
// directory, for the supervisor to archive. Anything not there yet, such as
// a database for a feature never used, is left out rather than failing.
func (a *app) stageOutpost(dir string) error {
	for _, name := range outpostDatabases {
		src := filepath.Join(a.home, name)
		if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := auth.Snapshot(src, filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("copy %s: %w", name, err)
		}
	}
	for _, name := range outpostFiles {
		if err := copyIfPresent(filepath.Join(a.home, name), filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	if err := stageConfig(a.configPath(), filepath.Join(dir, outpostConfig)); err != nil {
		return err
	}

	if err := stageDir(a.servicesDir(), filepath.Join(dir, "services")); err != nil {
		return err
	}
	// None until someone writes a task. tasks.db is left out: it's the
	// record of runs, and losing it can skip one but never repeat one.
	if _, err := os.Stat(a.tasksDir()); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return stageDir(a.tasksDir(), filepath.Join(dir, tasks.Dir))
}

// stageDir copies the files of src, but not its directories, into a new
// directory dst, which is empty if src isn't there.
func stageDir(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read %s: %w", src, err)
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if err := copyIfPresent(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// stageConfig copies config.toml without the Tailscale auth key, which is a
// reusable credential to join the tailnet and has no place in an archive
// that's kept for weeks. The file is otherwise copied line for line, so its
// comments survive. The copy is parsed afterwards and the backup fails if a
// key is somehow still in it, rather than archive one.
func stageConfig(src, dst string) error {
	body, err := os.ReadFile(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", src, err)
	}
	out, err := withoutAuthKey(string(body))
	if err != nil {
		return fmt.Errorf("read %s: %w", src, err)
	}
	var check struct {
		Tailscale struct {
			AuthKey string `toml:"auth_key"`
		} `toml:"tailscale"`
	}
	if _, err := toml.Decode(out, &check); err != nil {
		return fmt.Errorf("config.toml no longer parses with the auth key taken out: %w", err)
	}
	if check.Tailscale.AuthKey != "" {
		return errors.New("couldn't take the Tailscale auth key out of config.toml, so it wasn't backed up")
	}
	return os.WriteFile(dst, []byte(out), 0o600)
}

// withoutAuthKey drops the auth_key line from config.toml's [tailscale]
// section, leaving a comment in its place so a restore shows where it went.
func withoutAuthKey(body string) (string, error) {
	var b strings.Builder
	section := ""
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			section = strings.Trim(strings.SplitN(trimmed, "#", 2)[0], "[] \t")
		}
		key, _, isKey := strings.Cut(trimmed, "=")
		key = strings.Trim(strings.TrimSpace(key), `"'`)
		if isKey && section == "tailscale" && key == "auth_key" {
			b.WriteString("# auth_key was removed from this backup; set it again, or set TS_AUTHKEY\n")
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String(), sc.Err()
}

// copyIfPresent copies a file owner-only, doing nothing if it isn't there.
func copyIfPresent(src, dst string) error {
	in, err := os.Open(src)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("copy %s: %w", filepath.Base(src), err)
	}
	return out.Close()
}

// restoreOutpost puts the daemon's own data back from a _outpost archive. It
// runs with the daemon stopped, since the daemon holds the databases open,
// and works on the home directly, as `update --self` does for its swap.
//
// Everything it replaces is moved, not deleted, to
// backups/_outpost/replaced-<time>/ first, and moved back if anything fails
// partway.
func (a *app) restoreOutpost(timestamp string) error {
	if a.client().Available() {
		return errors.New("restore --outpost: the daemon is running and has these files open. Stop it first: " +
			"`outpost uninstall` if it runs under launchd or systemd (and `outpost install` afterwards), or stop `outpost serve`")
	}
	root := a.backupsDir()
	archive, err := backup.Find(root, manifest.OutpostArchiveName, timestamp)
	if err != nil {
		return fmt.Errorf("restore --outpost: %w", err)
	}
	note, err := backup.CheckBeforeRestore(archive)
	if err != nil {
		return err
	}

	staging, err := os.MkdirTemp(a.home, ".outpost-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	from := filepath.Join(staging, "data")
	if err := backup.Extract(archive.Path, from); err != nil {
		return err
	}

	// The current key goes into the restored config, so a restore on the
	// same machine doesn't leave the tailnet nodes unable to sign in. On a
	// new machine there's none, and the restore says to set it.
	keptKey := false
	if current, err := config.Load(a.configPath()); err == nil && current.Tailscale.AuthKey != "" {
		if _, err := os.Stat(filepath.Join(from, outpostConfig)); err == nil {
			if err := restoreAuthKey(filepath.Join(from, outpostConfig), current.Tailscale.AuthKey); err != nil {
				return err
			}
			keptKey = true
		}
	}

	replaced := filepath.Join(root, manifest.OutpostArchiveName, "replaced-"+time.Now().UTC().Format(backup.TimestampFormat))
	if err := os.MkdirAll(replaced, 0o700); err != nil {
		return err
	}
	type move struct{ from, to string }
	var done []move
	undo := func(cause error) error {
		for i := len(done) - 1; i >= 0; i-- {
			if err := os.Rename(done[i].to, done[i].from); err != nil {
				return fmt.Errorf("%w; and putting %s back failed (%v): what was there is in %s", cause, done[i].from, err, replaced)
			}
		}
		return cause
	}
	mv := func(src, dst string) error {
		if err := os.Rename(src, dst); err != nil {
			return err
		}
		done = append(done, move{src, dst})
		return nil
	}

	// Only these names are ever written into the home, whatever the archive
	// holds.
	var restored []string
	names := append(append(append([]string{}, outpostDatabases...), outpostFiles...), outpostConfig, "services", tasks.Dir)
	for _, name := range names {
		src := filepath.Join(from, name)
		if _, err := os.Lstat(src); err != nil {
			continue // not in this archive; the home's copy, if any, stays
		}
		dst := filepath.Join(a.home, name)
		// A database's -wal and -shm belong to the file being replaced: left
		// beside the restored one, SQLite would replay them into it.
		olds := []string{dst}
		if strings.HasSuffix(name, ".db") {
			olds = append(olds, dst+"-wal", dst+"-shm")
		}
		for _, old := range olds {
			if _, err := os.Lstat(old); err != nil {
				continue
			}
			if err := mv(old, filepath.Join(replaced, filepath.Base(old))); err != nil {
				return undo(fmt.Errorf("move aside %s: %w", old, err))
			}
		}
		if err := mv(src, dst); err != nil {
			return undo(fmt.Errorf("put back %s: %w", name, err))
		}
		restored = append(restored, name)
	}

	fmt.Fprintf(a.out, "Restored Outpost's own data from %s: %s.\n", archive.Timestamp, strings.Join(restored, ", "))
	if note != "" {
		fmt.Fprintf(a.out, "This backup %s.\n", note)
	}
	fmt.Fprintf(a.out, "What was there before is in %s.\n\n", replaced)
	fmt.Fprintln(a.out, "These are now as they were when the backup was made:")
	fmt.Fprintln(a.out, "  - users and passwords; sign-ins and access tokens made since are gone")
	fmt.Fprintln(a.out, "  - secrets: any rotated since are back to their old values, which may have been revoked")
	fmt.Fprintln(a.out, "  - push subscriptions made since are gone")
	fmt.Fprintln(a.out, "  - config.toml, the service manifests, and tasks if the backup has any")
	if !keptKey {
		fmt.Fprintln(a.out, "\nThe backup doesn't hold the Tailscale auth key. Set it again with `outpost config --authkey`, or set TS_AUTHKEY.")
	}
	fmt.Fprintln(a.out, "\nApps' own data isn't part of this: `outpost restore <app>` restores each. Then start the daemon again.")
	return nil
}

// restoreAuthKey puts key into the restored config.toml's [tailscale]
// section, in place of the comment the backup left.
func restoreAuthKey(path, key string) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	line := fmt.Sprintf("auth_key = %q", key)
	s := string(body)
	const marker = "# auth_key was removed from this backup; set it again, or set TS_AUTHKEY"
	switch {
	case strings.Contains(s, marker):
		s = strings.Replace(s, marker, line, 1)
	case strings.Contains(s, "\n[tailscale]\n") || strings.HasPrefix(s, "[tailscale]\n"):
		s = strings.Replace("\n"+s, "\n[tailscale]\n", "\n[tailscale]\n"+line+"\n", 1)[1:]
	default:
		s += "\n[tailscale]\n" + line + "\n"
	}
	var check config.Config
	if _, err := toml.Decode(s, &check); err != nil || check.Tailscale.AuthKey != key {
		return fmt.Errorf("couldn't carry the Tailscale auth key into the restored config.toml, so nothing was restored")
	}
	return os.WriteFile(path, []byte(s), 0o600)
}
