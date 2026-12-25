package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/config"
)

// archivesFor puts n archives for name under home's backups, a day apart.
func archivesFor(t *testing.T, home, name string, n int) {
	t.Helper()
	root := filepath.Join(home, "backups")
	if err := os.MkdirAll(filepath.Join(root, name), 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	for i := range n {
		if err := os.WriteFile(backup.ArchivePath(root, name, start.AddDate(0, 0, i)), []byte("archive"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func countArchives(t *testing.T, home, name string) int {
	t.Helper()
	as, err := backup.List(filepath.Join(home, "backups"), name)
	if err != nil {
		t.Fatal(err)
	}
	return len(as)
}

// On a home with no policy, a dry run lists and touches nothing; the real
// prune removes, and writes the default policy so later backups prune too.
func TestBackupPrune_OptsAnExistingHomeIn(t *testing.T) {
	home := shortHome(t)
	writeManifest(t, home, "alpha", freePort(t))
	archivesFor(t, home, "alpha", 30)
	runDaemon(t, home)

	out, _, err := runCLI(t, home, "backup", "--prune", "--dry-run")
	if err != nil {
		t.Fatalf("--prune --dry-run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "would remove") || !strings.Contains(out, "the default") {
		t.Errorf("dry run didn't say what it would do, or by which policy:\n%s", out)
	}
	if n := countArchives(t, home, "alpha"); n != 30 {
		t.Errorf("a dry run left %d of 30 archives", n)
	}
	if _, err := os.Stat(filepath.Join(home, "config.toml")); !os.IsNotExist(err) {
		t.Errorf("a dry run wrote config.toml (stat: %v)", err)
	}

	out, _, err = runCLI(t, home, "backup", "--prune")
	if err != nil {
		t.Fatalf("--prune: %v\n%s", err, out)
	}
	keep, _ := backup.Select(make30(), backup.DefaultPolicy)
	if n := countArchives(t, home, "alpha"); n != len(keep) {
		t.Errorf("%d archives left; the default policy keeps %d of these", n, len(keep))
	}
	cfg, err := config.Load(filepath.Join(home, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := cfg.Backup.Retention(); !ok || p != backup.DefaultPolicy {
		t.Errorf("after a prune, config.toml's policy is %+v (set: %v); want the default written", p, ok)
	}
}

// make30 is the archives archivesFor(…, 30) writes, for comparing with Select.
func make30() []backup.Archive {
	var out []backup.Archive
	start := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	for i := range 30 {
		ts := start.AddDate(0, 0, i)
		out = append(out, backup.Archive{Timestamp: ts.Format(backup.TimestampFormat), CreatedAt: ts})
	}
	return out
}

// A policy in config.toml is the one --prune goes by, as the file is now.
func TestBackupPrune_UsesTheFilesPolicy(t *testing.T) {
	home := shortHome(t)
	writeManifest(t, home, "alpha", freePort(t))
	archivesFor(t, home, "alpha", 10)
	if err := os.WriteFile(filepath.Join(home, "config.toml"),
		[]byte("[backup]\nkeep_last = 3\nkeep_weekly = 0\nkeep_monthly = 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runDaemon(t, home)

	out, _, err := runCLI(t, home, "backup", "alpha", "--prune")
	if err != nil {
		t.Fatalf("--prune: %v\n%s", err, out)
	}
	if n := countArchives(t, home, "alpha"); n != 3 {
		t.Errorf("%d archives left; keep_last = 3 keeps 3\n%s", n, out)
	}
	if !strings.Contains(out, "from [backup] in config.toml") {
		t.Errorf("didn't say the policy came from the file:\n%s", out)
	}
}

func TestBackupPrune_FlagsThatDontGoTogether(t *testing.T) {
	home := newHome(t)
	for _, args := range [][]string{
		{"backup", "--dry-run"},
		{"backup", "--prune", "--list", "alpha"},
		{"backup", "--prune", "--schedule", "daily"},
	} {
		if _, _, err := runCLI(t, home, args...); err == nil {
			t.Errorf("%v: want an error", args)
		}
	}
}

// A new home starts with the default policy written out; an existing home
// that has backups but no config.toml doesn't get one by saving a setting.
func TestNewHome_GetsTheDefaultRetention(t *testing.T) {
	fresh := filepath.Join(t.TempDir(), "home")
	if _, _, err := runCLI(t, fresh, "add", "demo", "--binary", "/bin/sleep"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(fresh, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := cfg.Backup.Retention(); !ok || p != backup.DefaultPolicy {
		t.Errorf("a new home's policy is %+v (set: %v); want the default", p, ok)
	}

	existing := newHome(t)
	archivesFor(t, existing, "alpha", 3)
	if _, _, err := runCLI(t, existing, "config", "--tailscale", "off"); err != nil {
		t.Fatal(err)
	}
	cfg, err = config.Load(filepath.Join(existing, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Backup.Retention(); ok {
		t.Error("saving a setting on a home with backups opted it into pruning")
	}
}

// `config --init` writes a home's first file too, so it writes the policy,
// unless the home already has backups.
func TestConfigInit_WritesTheDefaultRetention(t *testing.T) {
	for name, c := range map[string]struct {
		archives int
		want     bool
	}{"no backups": {0, true}, "has backups": {2, false}} {
		home := newHome(t)
		if c.archives > 0 {
			archivesFor(t, home, "alpha", c.archives)
		}
		if _, _, err := runCLI(t, home, "config", "--init"); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(filepath.Join(home, "config.toml"))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := cfg.Backup.Retention(); ok != c.want {
			t.Errorf("%s: config --init wrote a policy: %v; want %v", name, ok, c.want)
		}
	}
}
