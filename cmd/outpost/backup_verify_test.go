package main

import (
	"os"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/backup"
)

// backup --verify prints each archive's verdict and fails when any is
// damaged, so a scheduled run's exit status can be trusted.
func TestBackupVerify_SaysWhichAreDamaged(t *testing.T) {
	home := shortHome(t)
	writeManifest(t, home, "alpha", freePort(t))
	if err := os.MkdirAll(home+"/data/alpha", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home+"/data/alpha/data.txt", []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	runDaemon(t, home)

	if out, _, err := runCLI(t, home, "backup", "alpha"); err != nil {
		t.Fatalf("backup: %v\n%s", err, out)
	}
	out, _, err := runCLI(t, home, "backup", "--verify")
	if err != nil || !strings.Contains(out, "ok") || !strings.Contains(out, "All 1 read back as recorded.") {
		t.Fatalf("verifying a good backup: %v\n%s", err, out)
	}

	as, err := backup.List(home+"/backups", "alpha")
	if err != nil || len(as) != 1 {
		t.Fatalf("archives: %v, %v", as, err)
	}
	body, _ := os.ReadFile(as[0].Path)
	body[len(body)/2] ^= 0xff
	if err := os.WriteFile(as[0].Path, body, 0o600); err != nil {
		t.Fatal(err)
	}

	out, _, err = runCLI(t, home, "backup", "alpha", "--verify")
	if err == nil || !strings.Contains(err.Error(), "damaged") || !strings.Contains(out, "damaged") {
		t.Errorf("verifying a damaged backup: err %v\n%s", err, out)
	}

	if _, _, err := runCLI(t, home, "restore", "alpha"); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("restore from a damaged backup: %v", err)
	}
}

func TestBackupVerify_FlagsThatDontGoTogether(t *testing.T) {
	home := shortHome(t)
	for _, args := range [][]string{
		{"backup", "--verify", "--prune"},
		{"backup", "--verify", "--list", "alpha"},
		{"backup", "--verify", "--schedule", "daily"},
	} {
		if _, _, err := runCLI(t, home, args...); err == nil {
			t.Errorf("%v succeeded", args)
		}
	}
}
