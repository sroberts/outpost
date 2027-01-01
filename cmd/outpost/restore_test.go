package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withAnswer makes the terminal seam answer as a person would, or, with
// answer "", be no terminal at all.
func withAnswer(t *testing.T, answer string) {
	t.Helper()
	prevIn, prevTTY := answerIn, answerIsTerminal
	if answer == "" {
		answerIsTerminal = func() bool { return false }
	} else {
		answerIn = strings.NewReader(answer + "\n")
		answerIsTerminal = func() bool { return true }
	}
	t.Cleanup(func() { answerIn, answerIsTerminal = prevIn, prevTTY })
}

func seedData(t *testing.T, home, name, body string) {
	t.Helper()
	dir := filepath.Join(home, "data", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.txt"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func dataOf(t *testing.T, home, name string) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(home, "data", name, "data.txt"))
	return string(b)
}

func TestRestoreTo_UnpacksIntoARelativeFolder(t *testing.T) {
	home := shortHome(t)
	writeManifest(t, home, "alpha", freePort(t))
	seedData(t, home, "alpha", "v1")
	runDaemon(t, home)
	if _, _, err := runCLI(t, home, "backup", "alpha"); err != nil {
		t.Fatal(err)
	}
	seedData(t, home, "alpha", "v2")

	// A relative folder means relative to where the command runs, not the
	// daemon.
	t.Chdir(t.TempDir())
	out, _, err := runCLI(t, home, "restore", "alpha", "--to", "copy")
	if err != nil {
		t.Fatalf("restore --to: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join("copy", "data.txt")); string(b) != "v1" {
		t.Errorf("copy/data.txt is %q; want v1", b)
	}
	if got := dataOf(t, home, "alpha"); got != "v2" {
		t.Errorf("alpha's data is %q; restore --to changed it", got)
	}
	if !strings.Contains(out, "wasn't stopped or changed") {
		t.Errorf("output:\n%s", out)
	}
}

func TestRestoreAll_AsksAndThenRestoresEach(t *testing.T) {
	home := shortHome(t)
	writeManifest(t, home, "alpha", freePort(t))
	writeManifest(t, home, "beta", freePort(t))
	writeManifest(t, home, "gamma", freePort(t))
	seedData(t, home, "alpha", "a1")
	seedData(t, home, "beta", "b1")
	runDaemon(t, home)
	for _, n := range []string{"alpha", "beta"} {
		if _, _, err := runCLI(t, home, "backup", n); err != nil {
			t.Fatal(err)
		}
	}
	seedData(t, home, "alpha", "a2")
	seedData(t, home, "beta", "b2")

	// No terminal and no --yes: nothing happens.
	withAnswer(t, "")
	out, _, err := runCLI(t, home, "restore", "--all")
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("restore --all with no one to ask: %v\n%s", err, out)
	}
	if dataOf(t, home, "alpha") != "a2" || dataOf(t, home, "beta") != "b2" {
		t.Fatal("restore --all restored without asking")
	}
	if !strings.Contains(out, "gamma") || !strings.Contains(out, "no backups") {
		t.Errorf("didn't say gamma has nothing to restore:\n%s", out)
	}

	// Asked, and told no.
	withAnswer(t, "n")
	if _, _, err := runCLI(t, home, "restore", "--all"); err == nil || dataOf(t, home, "alpha") != "a2" {
		t.Fatalf("restore --all went ahead on a no: %v", err)
	}

	// Asked, and told yes.
	withAnswer(t, "y")
	out, _, err = runCLI(t, home, "restore", "--all")
	if err != nil {
		t.Fatalf("restore --all: %v\n%s", err, out)
	}
	if dataOf(t, home, "alpha") != "a1" || dataOf(t, home, "beta") != "b1" {
		t.Errorf("after restore --all: alpha %q, beta %q; want a1, b1", dataOf(t, home, "alpha"), dataOf(t, home, "beta"))
	}
	if !strings.Contains(out, "Restored 2 service(s)") {
		t.Errorf("output:\n%s", out)
	}

	// --yes needs no one to ask.
	seedData(t, home, "alpha", "a3")
	withAnswer(t, "")
	if _, _, err := runCLI(t, home, "restore", "--all", "--yes"); err != nil || dataOf(t, home, "alpha") != "a1" {
		t.Errorf("restore --all --yes: %v, alpha %q", err, dataOf(t, home, "alpha"))
	}
}

// writeReleased is a manifest that says which release of the app is
// installed, as `outpost add <url>` writes.
func writeReleased(t *testing.T, home, name, release string, port int) {
	t.Helper()
	body := fmt.Sprintf(`
name    = %q
runtime = "process"
binary  = "/bin/sleep"
args    = ["3600"]
port    = %d
storage = %q
tailscale_name = %q
source  = "example/%s"
release = %q
`, name, port, filepath.Join(home, "data", name), name, name, release)
	if err := os.WriteFile(filepath.Join(home, "services", name+".toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Data from a newer release than the one installed may not be readable by
// it, so a restore says so and asks.
func TestRestore_WarnsAboutABackupFromANewerRelease(t *testing.T) {
	home := shortHome(t)
	port := freePort(t)
	writeReleased(t, home, "alpha", "v2.0.0", port)
	seedData(t, home, "alpha", "v2 data")
	runDaemon(t, home)
	if out, _, err := runCLI(t, home, "backup", "alpha"); err != nil {
		t.Fatalf("backup: %v\n%s", err, out)
	}

	// The same release: no question.
	withAnswer(t, "")
	if out, _, err := runCLI(t, home, "restore", "alpha"); err != nil || strings.Contains(out, "newer release") {
		t.Fatalf("restoring under the same release: %v\n%s", err, out)
	}

	// Rolled back to an older release since.
	writeReleased(t, home, "alpha", "v1.4.0", port)
	if out, _, err := runCLI(t, home, "apply"); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	seedData(t, home, "alpha", "v1 data")

	out, _, err := runCLI(t, home, "restore", "alpha")
	if err == nil || !strings.Contains(out, "made by alpha v2.0.0, and v1.4.0 is installed") {
		t.Fatalf("no warning, or it went ahead with no one to ask: %v\n%s", err, out)
	}
	if got := dataOf(t, home, "alpha"); got != "v1 data" {
		t.Errorf("restored without asking: %q", got)
	}

	withAnswer(t, "y")
	if out, _, err := runCLI(t, home, "restore", "alpha"); err != nil {
		t.Fatalf("restore after a yes: %v\n%s", err, out)
	}
	if got := dataOf(t, home, "alpha"); got != "v2 data" {
		t.Errorf("after a yes: %q", got)
	}

	withAnswer(t, "")
	seedData(t, home, "alpha", "v1 data")
	if _, _, err := runCLI(t, home, "restore", "alpha", "--yes"); err != nil || dataOf(t, home, "alpha") != "v2 data" {
		t.Errorf("restore --yes: %v, %q", err, dataOf(t, home, "alpha"))
	}
}

func TestRestore_FlagsThatDontGoTogether(t *testing.T) {
	home := shortHome(t)
	for _, args := range [][]string{
		{"restore", "--all", "--outpost"},
		{"restore", "alpha", "--to", "x", "--all"},
		{"restore", "--outpost", "--to", "x"},
		{"restore", "--all", "alpha"},
	} {
		if _, _, err := runCLI(t, home, args...); err == nil {
			t.Errorf("%v succeeded", args)
		}
	}
}
