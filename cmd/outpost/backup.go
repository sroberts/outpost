package main

import (
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/sroberts/outpost/internal/size"

	"github.com/sroberts/outpost/internal/autostart"
	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/config"
	"github.com/sroberts/outpost/internal/ipc"
	"github.com/sroberts/outpost/internal/supervisor"
)

// cmdBackup archives one service's storage, or every service's (§12).
func (a *app) cmdBackup(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(a.err)
	list := fs.Bool("list", false, "list existing backups instead of making one")
	schedule := fs.String("schedule", "", "install a recurring backup: hourly, daily or weekly")
	at := fs.String("at", "03:00", "time of day for a daily or weekly schedule (HH:MM)")
	system := fs.Bool("system", false, "install the schedule as a boot-time job (needs root)")
	enable := fs.Bool("enable", false, "run the commands that activate the schedule")
	unschedule := fs.Bool("unschedule", false, "remove a previously installed schedule")
	prune := fs.Bool("prune", false, "remove older backups that [backup] in config.toml doesn't keep, instead of making one")
	dryRun := fs.Bool("dry-run", false, "with --prune, list what would be removed and remove nothing")
	verify := fs.Bool("verify", false, "read existing backups back and check them against their checksums, instead of making one")
	positional, err := parseOptionalService(fs, "backup", args)
	if err != nil {
		return err
	}
	// The service name is optional here: no name means every service.
	var name string
	if len(positional) > 0 {
		name = positional[0]
	}
	if len(positional) > 1 {
		return fmt.Errorf("backup: unexpected argument %q", positional[1])
	}

	if *dryRun && !*prune {
		return fmt.Errorf("backup: --dry-run goes with --prune")
	}
	if *prune && (*list || *schedule != "" || *unschedule) {
		return fmt.Errorf("backup: --prune can't be combined with --list, --schedule or --unschedule")
	}
	if *verify && (*prune || *list || *schedule != "" || *unschedule) {
		return fmt.Errorf("backup: --verify can't be combined with --prune, --list, --schedule or --unschedule")
	}

	// Scheduling writes an init-system job; it does not need a running daemon.
	if *schedule != "" || *unschedule {
		return a.manageSchedule(name, *schedule, *at, *system, *enable, *unschedule)
	}

	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}

	if *prune {
		return a.pruneBackups(c, name, *dryRun)
	}
	if *verify {
		return a.verifyBackups(c, name)
	}

	if *list {
		if name == "" {
			return fmt.Errorf("backup --list: a service name is required")
		}
		archives, err := c.Backups(name)
		if err != nil {
			return err
		}
		if len(archives) == 0 {
			fmt.Fprintf(a.out, "no backups for %s\n", name)
			return nil
		}
		tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TIMESTAMP\tAGE\tSIZE\tPATH")
		for _, ar := range archives {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n",
				ar.Timestamp, truncateDur(time.Since(ar.CreatedAt)), humanSize(ar.Size), ar.Path)
		}
		return tw.Flush()
	}

	if name == "" {
		fmt.Fprintln(a.out, "backing up every service (each is stopped and restarted in turn)")
	}
	archives, msg, err := c.Backup(name)
	if err != nil {
		return err
	}
	for _, ar := range archives {
		fmt.Fprintf(a.out, "  %-20s %s (%s)\n", ar.Service, ar.Timestamp, humanSize(ar.Size))
	}
	if msg != "" {
		fmt.Fprintln(a.out, msg)
	}
	return nil
}

// pruneBackups removes, or with dryRun lists, the archives the retention
// policy doesn't keep. Run for real on a home with no policy, it writes the
// default to config.toml: asking to prune is the opt-in the design calls for
// (docs/design/backup.md, "Retention"), and from then on each backup prunes.
func (a *app) pruneBackups(c *ipc.Client, name string, dryRun bool) error {
	policy, configured := a.config.Backup.Retention()
	if !configured {
		policy = a.config.Backup.PrunePolicy()
	}
	from := "from [backup] in config.toml"
	if !configured {
		from = "the default"
	}
	fmt.Fprintf(a.out, "Keeping %s (%s).\n", policy, from)

	pruned, err := c.PruneBackups(name, policy, dryRun)
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	var freed int64
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	for _, p := range pruned {
		total := p.Kept + len(p.Removed)
		switch {
		case total == 0:
			fmt.Fprintf(tw, "  %s\tno backups\n", p.Service)
		case len(p.Removed) == 0:
			fmt.Fprintf(tw, "  %s\tnothing to remove, %d kept\n", p.Service, p.Kept)
		default:
			fmt.Fprintf(tw, "  %s\t%s %d of %d\t%s\n", p.Service, verb, len(p.Removed), total, humanSize(p.Freed))
		}
		freed += p.Freed
	}
	if ferr := tw.Flush(); ferr != nil && err == nil {
		err = ferr
	}
	if err != nil {
		return err
	}

	switch {
	case dryRun && freed > 0:
		fmt.Fprintf(a.out, "That would free %s. Run it again without --dry-run to remove them.\n", humanSize(freed))
	case dryRun:
		fmt.Fprintln(a.out, "Nothing would be removed.")
	case freed > 0:
		fmt.Fprintf(a.out, "Freed %s.\n", humanSize(freed))
	}
	if dryRun || configured {
		return nil
	}
	cfg := a.config
	cfg.Backup = config.DefaultBackup()
	if err := config.Save(a.configPath(), cfg); err != nil {
		return fmt.Errorf("the backups were pruned, but the policy couldn't be written to config.toml, so later backups won't prune: %w", err)
	}
	a.config = cfg
	fmt.Fprintf(a.out, "Wrote this policy to [backup] in %s, so each backup from now on removes older ones the same way.\n", a.configPath())
	a.hintRestart()
	return nil
}

// verifyBackups reads back every archive of one service, or all of them, and
// prints what each was found to be. It fails when any is damaged, so a
// scheduled run's exit status says whether the backups can be trusted.
func (a *app) verifyBackups(c *ipc.Client, name string) error {
	verified, err := c.VerifyBackups(name)
	counts := map[backup.Verdict]int{}
	tw := tabwriter.NewWriter(a.out, 0, 0, 2, ' ', 0)
	for _, v := range verified {
		counts[v.Verdict]++
		// A good archive is one line; one that isn't says why.
		line := fmt.Sprintf("  %s\t%s\t%s\t%s", v.Archive.Service, v.Archive.Timestamp, humanSize(v.Archive.Size), v.Verdict)
		if v.Detail != "" {
			line += ": " + v.Detail
		}
		fmt.Fprintln(tw, line)
	}
	if ferr := tw.Flush(); ferr != nil && err == nil {
		err = ferr
	}
	if err != nil {
		return err
	}
	total := len(verified)
	switch {
	case total == 0:
		fmt.Fprintln(a.out, "No backups to check.")
		return nil
	case counts[backup.VerdictDamaged] > 0:
		return fmt.Errorf("%d of %d backup(s) are damaged and shouldn't be restored from", counts[backup.VerdictDamaged], total)
	}
	msg := fmt.Sprintf("All %d read back as recorded.", total)
	if n := counts[backup.VerdictUnchecked]; n > 0 {
		msg = fmt.Sprintf("%d read back as recorded. %d read back but were made before Outpost recorded checksums, so there was nothing to compare them with.", counts[backup.VerdictOK], n)
	}
	fmt.Fprintln(a.out, msg)
	return nil
}

// retention is the policy the daemon prunes by after each backup, or nil when
// config.toml sets none, so an existing install prunes nothing until it opts in.
func retention(cfg config.Config) *backup.Policy {
	if p, ok := cfg.Backup.Retention(); ok {
		return &p
	}
	return nil
}

// cmdRestore replaces a service's storage from an archive, or, with --to,
// unpacks one somewhere else, or with --all restores every service.
func (a *app) cmdRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(a.err)
	outpost := fs.Bool("outpost", false, "restore Outpost's own data (users, secrets, config, manifests) rather than an app's; the daemon must be stopped")
	to := fs.String("to", "", "unpack the backup into this empty directory instead, leaving the service as it is")
	all := fs.Bool("all", false, "restore every service from its newest backup")
	yes := fs.Bool("yes", false, "don't ask before going ahead")
	rest, err := parseOptionalService(fs, "restore", args)
	if err != nil {
		return err
	}
	if n := countTrue(*outpost, *to != "", *all); n > 1 {
		return fmt.Errorf("restore: --outpost, --to and --all each go on their own")
	}
	if *outpost {
		// `restore --outpost [timestamp]`: the one positional is a time.
		if len(rest) > 1 {
			return fmt.Errorf("restore --outpost: unexpected argument %q", rest[1])
		}
		timestamp := ""
		if len(rest) == 1 {
			timestamp = rest[0]
		}
		return a.restoreOutpost(timestamp)
	}
	if *all {
		if len(rest) > 0 {
			return fmt.Errorf("restore --all: unexpected argument %q; it restores every service from its newest backup", rest[0])
		}
		return a.restoreAll(*yes)
	}
	if len(rest) == 0 {
		return fmt.Errorf("restore: a service name is required (`outpost restore <service> [timestamp]`)")
	}
	name := rest[0]
	timestamp := ""
	if len(rest) > 1 {
		timestamp = rest[1]
	}
	if len(rest) > 2 {
		return fmt.Errorf("restore: unexpected argument %q", rest[2])
	}

	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}

	if *to != "" {
		return a.restoreTo(c, name, timestamp, *to)
	}

	archive, err := pickArchive(c, name, timestamp)
	if err != nil {
		return err
	}
	if warning := a.newerRelease(c, archive); warning != "" {
		fmt.Fprintln(a.out, warning)
		if err := a.confirm(*yes, "Restore it anyway?"); err != nil {
			return err
		}
	}

	// Restoring discards whatever the service has written since the backup, so
	// name what is about to happen before it happens.
	target := timestamp
	if target == "" {
		target = "the most recent backup"
	}
	fmt.Fprintf(a.out, "restoring %s from %s; current contents of its storage directory will be replaced\n", name, target)

	msg, err := c.Restore(name, archive.Timestamp)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, msg)
	return nil
}

// manageSchedule installs or removes a recurring backup, using launchd or
// systemd rather than a scheduler inside Outpost (§10).
func (a *app) manageSchedule(service, cadence, at string, system, enable, remove bool) error {
	sched, err := autostart.SchedulerFor(runtime.GOOS)
	if err != nil {
		return err
	}

	binary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the outpost binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(binary); err == nil {
		binary = resolved
	}
	home, err := filepath.Abs(a.home)
	if err != nil {
		return err
	}

	job := autostart.BackupSchedule{
		Config:  autostart.Config{Label: autostart.DefaultLabel, Binary: binary, Home: home},
		Service: service,
	}
	if system {
		job.Scope = autostart.System
		u, err := user.Current()
		if err != nil {
			return fmt.Errorf("determine the user to run as: %w", err)
		}
		job.User = u.Username
	}

	unitPath, err := sched.BackupUnitPath(job)
	if err != nil {
		return err
	}

	legacy, err := autostart.LegacyBackupUnits(runtime.GOOS, job)
	if err != nil {
		return err
	}

	if remove {
		if _, err := os.Stat(unitPath); os.IsNotExist(err) {
			if len(legacy) > 0 {
				return a.clearLegacyBackup(job, legacy, true)
			}
			return fmt.Errorf("no backup schedule installed at %s", unitPath)
		}
		if err := a.clearLegacyBackup(job, legacy, true); err != nil {
			return err
		}
		if err := a.runAll(autostart.BackupDisableCommands(runtime.GOOS, unitPath, job)); err != nil {
			fmt.Fprintf(a.err, "outpost: could not stop the schedule (expected if it was never enabled): %v\n", err)
		}
		// systemd writes a service beside the timer; remove both.
		for _, p := range []string{unitPath, strings.TrimSuffix(unitPath, ".timer") + ".service"} {
			if p == unitPath || strings.HasSuffix(unitPath, ".timer") {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					return fmt.Errorf("remove %s: %w", p, err)
				}
				fmt.Fprintf(a.out, "removed %s\n", p)
			}
		}
		return nil
	}

	parsed, err := autostart.ParseCadence(cadence)
	if err != nil {
		return err
	}
	job.Cadence = parsed
	if job.Hour, job.Minute, err = parseTimeOfDay(at); err != nil {
		return err
	}
	if err := a.ensureLayout(); err != nil {
		return err
	}

	written, err := autostart.WriteBackupUnits(runtime.GOOS, job)
	if err != nil {
		return err
	}
	for _, p := range written {
		fmt.Fprintf(a.out, "wrote %s\n", p)
	}
	fmt.Fprintf(a.out, "  %s\n", job.Describe())
	fmt.Fprintln(a.out, "  Each run stops the service, archives its storage, and starts it again.")

	commands := autostart.BackupEnableCommands(runtime.GOOS, unitPath, job)
	if !enable {
		fmt.Fprintln(a.out, "\nTo activate it:")
		for _, cmd := range commands {
			fmt.Fprintf(a.out, "  %s\n", strings.Join(cmd, " "))
		}
		fmt.Fprintln(a.out, "\nOr re-run with --enable. To undo: outpost backup --unschedule")
		return a.clearLegacyBackup(job, legacy, false)
	}
	if err := a.runAll(commands); err != nil {
		return err
	}
	// Only once the new timer is running: clearing the old one first would
	// leave no schedule at all if writing or enabling the new one failed.
	return a.clearLegacyBackup(job, legacy, true)
}

// clearLegacyBackup deals with the backup.service and backup.timer an older
// Outpost wrote on systemd (#20), so an upgrade does not leave a second timer
// running the same backup. With stop it disables the old timer and removes
// both files. Without it -- the operator asked us not to touch systemctl -- or
// when disabling fails, it leaves them and prints the commands, since a timer
// whose file is gone can stay enabled behind a dangling symlink.
func (a *app) clearLegacyBackup(job autostart.BackupSchedule, legacy []string, stop bool) error {
	if len(legacy) == 0 {
		return nil
	}
	// Only a timer can be enabled; with just the service left there is
	// nothing to disable, and asking systemctl would fail on the missing unit.
	var commands [][]string
	for _, p := range legacy {
		if strings.HasSuffix(p, ".timer") {
			commands = autostart.LegacyBackupDisableCommands(job)
		}
	}
	if stop {
		err := a.runAll(commands)
		if err == nil {
			for _, p := range legacy {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					return fmt.Errorf("remove the old %s: %w", p, err)
				}
				fmt.Fprintf(a.out, "removed %s (the old, unnamespaced name)\n", p)
			}
			return nil
		}
		fmt.Fprintf(a.err, "outpost: could not stop the old backup timer, so its files are left in place: %v\n", err)
	}
	fmt.Fprintln(a.out, "An older Outpost scheduled backups under an unnamespaced name. Remove it with:")
	for _, cmd := range commands {
		fmt.Fprintf(a.out, "  %s\n", strings.Join(cmd, " "))
	}
	rm := []string{"rm"}
	if job.Scope == autostart.System {
		rm = []string{"sudo", "rm"}
	}
	fmt.Fprintf(a.out, "  %s\n", strings.Join(append(rm, legacy...), " "))
	return nil
}

// parseTimeOfDay reads an HH:MM value.
func parseTimeOfDay(s string) (hour, minute int, err error) {
	h, m, ok := strings.Cut(s, ":")
	if !ok {
		return 0, 0, fmt.Errorf("--at must be HH:MM; got %q", s)
	}
	if hour, err = strconv.Atoi(h); err != nil {
		return 0, 0, fmt.Errorf("--at hour %q is not a number", h)
	}
	if minute, err = strconv.Atoi(m); err != nil {
		return 0, 0, fmt.Errorf("--at minute %q is not a number", m)
	}
	if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return 0, 0, fmt.Errorf("--at %q is not a valid time of day", s)
	}
	return hour, minute, nil
}

// humanSize renders a byte count in the units the portal uses.
func humanSize(n int64) string {
	if n < 0 {
		n = 0
	}
	return size.Bytes(uint64(n))
}

// backupSchedule is how often the backups `outpost backup --schedule`
// installed for this home run, and the one service they cover if they name
// one: zero with none installed. With several, the most frequent that covers
// every service wins, then the most frequent of the rest.
func (a *app) backupSchedule() (every time.Duration, service string) {
	found, err := autostart.ReadBackupSchedules(runtime.GOOS, autostart.DefaultLabel)
	if err != nil {
		return 0, ""
	}
	home, err := filepath.Abs(a.home)
	if err != nil {
		return 0, ""
	}
	for _, all := range []bool{true, false} {
		for _, b := range found {
			if b.Home != home || (b.Service == "") != all {
				continue
			}
			if e := b.Cadence.Every(); every == 0 || e < every {
				every, service = e, b.Service
			}
		}
		if every > 0 {
			return every, service
		}
	}
	return 0, ""
}

// backupLines is what `status` says about a service's backups: the newest,
// how many there are, whether scheduled ones look overdue, and, while no
// retention policy is set, that none are ever removed.
func (a *app) backupLines(st supervisor.ServiceStatus) []string {
	if st.LastBackup.IsZero() {
		lines := []string{fmt.Sprintf("  last backup:   never (`outpost backup %s` makes one)", st.Name)}
		if st.BackupOverdue != "" {
			lines[0] = fmt.Sprintf("  last backup:   never; backups are scheduled, so check %s", backupLogs(a.home))
		}
		return lines
	}
	lines := []string{
		fmt.Sprintf("  last backup:   %s ago (%s)", truncateDur(time.Since(st.LastBackup)), humanSize(st.LastBackupSize)),
		fmt.Sprintf("  backups:       %d, %s in all", st.Backups, humanSize(st.BackupsSize)),
	}
	if st.BackupOverdue != "" {
		lines = append(lines, fmt.Sprintf("  warning:       %s; check %s", st.BackupOverdue, backupLogs(a.home)))
	}
	if _, configured := a.config.Backup.Retention(); !configured && st.Backups > 1 {
		lines[1] += "; none are ever removed, as config.toml has no [backup] section (`outpost backup --prune --dry-run` shows what the default would remove)"
	}
	return lines
}

// backupLogs is where a scheduled backup's output goes, for a warning to
// point at.
func backupLogs(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "logs", "backup.err.log")
	}
	return "`journalctl --user -u " + autostart.BackupUnitName(autostart.DefaultLabel) + "`"
}
