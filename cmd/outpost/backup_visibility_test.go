package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/autostart"
	"github.com/sroberts/outpost/internal/tsdetect"
)

func TestStatus_SaysWhenItWasLastBackedUp(t *testing.T) {
	home := shortHome(t)
	writeManifest(t, home, "alpha", freePort(t))
	seedData(t, home, "alpha", "v1")
	runDaemon(t, home)

	out, _, err := runCLI(t, home, "status", "alpha")
	if err != nil || !strings.Contains(out, "last backup:   never") {
		t.Fatalf("status before a backup: %v\n%s", err, out)
	}
	for range 2 {
		if _, _, err := runCLI(t, home, "backup", "alpha"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1100 * time.Millisecond) // archive names are to the second
	}
	out, _, err = runCLI(t, home, "status", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"last backup:   ", " ago (", "backups:       2, ", "none are ever removed"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}

	// With a retention policy there's nothing to point out.
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[backup]\nkeep_last = 7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, _ = runCLI(t, home, "status", "alpha"); strings.Contains(out, "none are ever removed") {
		t.Errorf("status with a policy still says none are removed:\n%s", out)
	}
}

// installOffer runs a fresh install in a sandbox, answering the schedule
// question with answer ("" for no terminal), and reports what was scheduled.
func installOffer(t *testing.T, answer string, args ...string) (string, []autostart.BackupSchedule) {
	t.Helper()
	sandboxUnitDir(t)
	stubDetect(t, tsdetect.Result{})
	prev := initProbe
	initProbe = func([]string) bool { return false }
	t.Cleanup(func() { initProbe = prev })
	if answer == "" {
		stubAnswers(t, nil)
	} else {
		stubAnswers(t, ptr(answer+"\n"))
	}
	home := filepath.Join(t.TempDir(), "home")
	out, _, err := runCLI(t, home, append([]string{"install", "--no-tailscale"}, args...)...)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	found, err := autostart.ReadBackupSchedules(runtime.GOOS, autostart.DefaultLabel)
	if err != nil {
		t.Fatal(err)
	}
	return out, found
}

func TestInstall_OffersABackupSchedule(t *testing.T) {
	t.Run("yes", func(t *testing.T) {
		out, found := installOffer(t, "y")
		if len(found) != 1 || found[0].Cadence != autostart.Daily || found[0].Hour != 3 || found[0].Service != "" {
			t.Errorf("scheduled %+v\n%s", found, out)
		}
	})
	t.Run("enter means yes", func(t *testing.T) {
		if _, found := installOffer(t, " "); len(found) != 1 {
			t.Errorf("scheduled %+v", found)
		}
	})
	t.Run("no", func(t *testing.T) {
		out, found := installOffer(t, "n")
		if len(found) != 0 || !strings.Contains(out, "No schedule, then") {
			t.Errorf("scheduled %+v on a no\n%s", found, out)
		}
	})
	t.Run("no terminal", func(t *testing.T) {
		out, found := installOffer(t, "")
		if len(found) != 0 || !strings.Contains(out, "No backups are scheduled.") {
			t.Errorf("scheduled %+v with no one to ask\n%s", found, out)
		}
	})
	t.Run("flag", func(t *testing.T) {
		if _, found := installOffer(t, "", "--backup-schedule", "weekly"); len(found) != 1 || found[0].Cadence != autostart.Weekly {
			t.Errorf("scheduled %+v", found)
		}
	})
	t.Run("none", func(t *testing.T) {
		out, found := installOffer(t, "", "--backup-schedule", "none")
		if len(found) != 0 || strings.Contains(out, "No backups are scheduled") {
			t.Errorf("scheduled %+v, or still offered\n%s", found, out)
		}
	})
}

func TestInstall_BackupScheduleFlagIsChecked(t *testing.T) {
	sandboxUnitDir(t)
	if _, _, err := runCLI(t, filepath.Join(t.TempDir(), "h"), "install", "--no-tailscale", "--backup-schedule", "monthly"); err == nil {
		t.Error("--backup-schedule monthly was accepted")
	}
}

// A home with a schedule already isn't asked again, and a schedule for
// another home doesn't count.
func TestBackupSchedule_IsThisHomes(t *testing.T) {
	sandboxUnitDir(t)
	home, _ := filepath.Abs(filepath.Join(t.TempDir(), "home"))
	a := &app{home: home}
	if every, _ := a.backupSchedule(); every != 0 {
		t.Fatalf("with nothing installed: %s", every)
	}
	other := autostart.BackupSchedule{Config: autostart.Config{Label: autostart.DefaultLabel, Binary: "/bin/outpost", Home: "/somewhere/else"}, Cadence: autostart.Hourly}
	if _, err := autostart.WriteBackupUnits(runtime.GOOS, other); err != nil {
		t.Fatal(err)
	}
	if every, _ := a.backupSchedule(); every != 0 {
		t.Errorf("another home's schedule counted: %s", every)
	}
	mine := other
	mine.Home, mine.Cadence, mine.Service = home, autostart.Daily, "yarr"
	if _, err := autostart.WriteBackupUnits(runtime.GOOS, mine); err != nil {
		t.Fatal(err)
	}
	if every, svc := a.backupSchedule(); every != 24*time.Hour || svc != "yarr" {
		t.Errorf("this home's schedule: %s, %q", every, svc)
	}
}
