package main

import (
	"bufio"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/ipc"
)

// pickArchive is the archive a restore of name would use: the one at
// timestamp, or the newest.
func pickArchive(c *ipc.Client, name, timestamp string) (backup.Archive, error) {
	archives, err := c.Backups(name)
	if err != nil {
		return backup.Archive{}, err
	}
	if len(archives) == 0 {
		return backup.Archive{}, fmt.Errorf("no backups for %s", name)
	}
	if timestamp == "" {
		return archives[0], nil
	}
	for _, ar := range archives {
		if ar.Timestamp == timestamp {
			return ar, nil
		}
	}
	return backup.Archive{}, fmt.Errorf("no backup for %s at %s", name, timestamp)
}

// newerRelease is a warning when archive was made by a newer release of the
// app than the one installed: that release may have changed its data in a
// way the installed one can't read (docs/design/backup.md, "Format and
// metadata"). Empty when it wasn't, or when there's nothing to compare: an
// archive with no record of its release, an app with no release, or tags
// that aren't versions.
func (a *app) newerRelease(c *ipc.Client, archive backup.Archive) string {
	if archive.Release == "" {
		return ""
	}
	st, err := c.Status(archive.Service)
	if err != nil || st.Release == "" {
		return ""
	}
	if cmp, ok := compareReleases(archive.Release, st.Release); !ok || cmp <= 0 {
		return ""
	}
	return fmt.Sprintf("The backup of %s at %s was made by %s %s, and %s is installed. "+
		"A newer release may have changed its data in a way an older one can't read. "+
		"`outpost update %s` installs the newest release first.",
		archive.Service, archive.Timestamp, archive.Service, archive.Release, st.Release, archive.Service)
}

// confirm asks a yes-or-no question on the terminal. Without one, there's no
// one to ask, so it refuses and says how to go ahead.
func (a *app) confirm(yes bool, question string) error {
	if yes {
		return nil
	}
	if !answerIsTerminal() {
		return errors.New("nothing was restored: run it again with --yes to go ahead")
	}
	fmt.Fprintf(a.out, "%s [y/N] ", question)
	line, _ := bufio.NewReader(answerIn).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	}
	return errors.New("nothing was restored")
}

// restoreTo unpacks a backup into a directory of its own, leaving the
// service alone. The daemon does the unpacking, so the path is made absolute
// here, where it means what the person typing it meant.
func (a *app) restoreTo(c *ipc.Client, name, timestamp, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	msg, err := c.RestoreTo(name, timestamp, abs)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, msg)
	fmt.Fprintf(a.out, "%s itself wasn't stopped or changed.\n", name)
	return nil
}

// restoreAll restores every declared service from its newest backup, after
// saying which archive each would get and asking once. It carries on past a
// service that fails, and says which did. Outpost's own data isn't part of
// it: that's `restore --outpost`, with the daemon stopped.
func (a *app) restoreAll(yes bool) error {
	c := a.client()
	if !c.Available() {
		return errNoDaemon()
	}
	services, err := c.List()
	if err != nil {
		return err
	}
	type plan struct {
		name    string
		archive backup.Archive
	}
	var (
		plans    []plan
		warnings []string
	)
	fmt.Fprintln(a.out, "Each of these is stopped, its storage replaced from the backup, and started again.")
	fmt.Fprintln(a.out, "Anything written since that backup is lost.")
	for _, st := range services {
		archive, err := pickArchive(c, st.Name, "")
		if err != nil {
			fmt.Fprintf(a.out, "  %-20s no backups; left as it is\n", st.Name)
			continue
		}
		fmt.Fprintf(a.out, "  %-20s from %s (%s)\n", st.Name, archive.Timestamp, humanSize(archive.Size))
		plans = append(plans, plan{st.Name, archive})
		if w := a.newerRelease(c, archive); w != "" {
			warnings = append(warnings, w)
		}
	}
	if len(plans) == 0 {
		fmt.Fprintln(a.out, "No service has a backup to restore.")
		return nil
	}
	for _, w := range warnings {
		fmt.Fprintln(a.out, w)
	}
	if err := a.confirm(yes, fmt.Sprintf("Restore %d service(s)?", len(plans))); err != nil {
		return err
	}

	var failed []string
	for _, p := range plans {
		msg, err := c.Restore(p.name, p.archive.Timestamp)
		if err != nil {
			fmt.Fprintf(a.out, "  %-20s failed: %v\n", p.name, err)
			failed = append(failed, p.name)
			continue
		}
		fmt.Fprintf(a.out, "  %-20s %s\n", p.name, msg)
	}
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d restore(s) failed: %s", len(failed), len(plans), strings.Join(failed, ", "))
	}
	fmt.Fprintf(a.out, "Restored %d service(s). Outpost's own data isn't part of this; that's `outpost restore --outpost`, with the daemon stopped.\n", len(plans))
	return nil
}

func countTrue(bs ...bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}
