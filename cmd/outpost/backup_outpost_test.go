package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/manifest"
	"github.com/sroberts/outpost/internal/runtime"
	"github.com/sroberts/outpost/internal/state"
	"github.com/sroberts/outpost/internal/supervisor"
)

// Not a real key: what matters is that this string never reaches an archive.
const fakeKey = "tskey-auth-notreal-0000"

func TestWithoutAuthKey(t *testing.T) {
	in := `# my config
gateway = true

[tailscale]
# comment kept
auth_key = "` + fakeKey + `"
hostname = "box"

[other]
auth_key = "not tailscale's, so kept"
`
	out, err := withoutAuthKey(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, fakeKey) {
		t.Errorf("the key is still there:\n%s", out)
	}
	for _, want := range []string{"# my config", "# comment kept", `hostname = "box"`, `auth_key = "not tailscale's, so kept"`, "# auth_key was removed"} {
		if !strings.Contains(out, want) {
			t.Errorf("lost %q:\n%s", want, out)
		}
	}
}

// A key written some other way than a line in [tailscale] can't be taken out
// line by line; the backup fails rather than archive it.
func TestStageConfig_RefusesAKeyItCantRemove(t *testing.T) {
	for _, body := range []string{
		`tailscale.auth_key = "` + fakeKey + `"`,
		`tailscale = { auth_key = "` + fakeKey + `" }`,
	} {
		dir := t.TempDir()
		src := filepath.Join(dir, "config.toml")
		if err := os.WriteFile(src, []byte(body+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, "copy.toml")
		if err := stageConfig(src, dst); err == nil {
			t.Errorf("staged %q", body)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Errorf("wrote a copy of %q", body)
		}
	}
}

// outpostHome is a home with a user, a secrets key, a theme, a config with
// an auth key, one manifest, and a state.db that mustn't be archived.
func outpostHome(t *testing.T) *app {
	t.Helper()
	home := shortHome(t)
	writeAuthDB(t, home)
	for name, body := range map[string]string{
		"secrets.key":       "key-v1",
		"portal-theme.json": `{"theme":"lamp"}`,
		"config.toml":       "[tailscale]\nauth_key = \"" + fakeKey + "\"\n",
	} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest(t, home, "alpha", freePort(t))
	return &app{home: home, out: &bytes.Buffer{}, err: &bytes.Buffer{}}
}

// backupOutpostOf makes a _outpost archive of a's home, through the
// supervisor as the daemon does, and returns it.
func backupOutpostOf(t *testing.T, a *app) backup.Archive {
	t.Helper()
	store, err := state.Open(filepath.Join(a.home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	sup, err := supervisor.New(supervisor.Options{
		ServicesDir:    a.servicesDir(),
		Store:          store,
		ProcessRuntime: &runtime.ProcessRuntime{LogDir: a.logsDir()},
		BackupDir:      a.backupsDir(),
		OutpostFiles:   a.stageOutpost,
	})
	if err != nil {
		t.Fatal(err)
	}
	made, err := sup.Backup(context.Background(), manifest.OutpostArchiveName)
	if err != nil {
		t.Fatal(err)
	}
	return made
}

func users(t *testing.T, home string) []string {
	t.Helper()
	s, err := auth.Open(filepath.Join(home, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	us, err := s.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, u := range us {
		names = append(names, u.Username)
	}
	return names
}

func TestBackupOutpost_HoldsTheDaemonsDataAndNotTheKey(t *testing.T) {
	a := outpostHome(t)
	made := backupOutpostOf(t, a)

	if v := backup.Verify(made); v.Verdict != backup.VerdictOK {
		t.Fatalf("the archive verified as %s: %s", v.Verdict, v.Detail)
	}
	out := filepath.Join(t.TempDir(), "x")
	if err := backup.Extract(made.Path, out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"auth.db", "secrets.key", "portal-theme.json", "config.toml", "services/alpha.toml"} {
		if _, err := os.Stat(filepath.Join(out, want)); err != nil {
			t.Errorf("the archive has no %s: %v", want, err)
		}
	}
	for _, never := range []string{"state.db", "backups", "bin", "tsnet", "logs", "auth.db-wal"} {
		if _, err := os.Stat(filepath.Join(out, never)); err == nil {
			t.Errorf("the archive holds %s", never)
		}
	}
	cfg, _ := os.ReadFile(filepath.Join(out, "config.toml"))
	if strings.Contains(string(cfg), fakeKey) {
		t.Errorf("the archived config.toml holds the auth key:\n%s", cfg)
	}
	body, _ := os.ReadFile(made.Path)
	if bytes.Contains(body, []byte(fakeKey)) {
		t.Error("the auth key is somewhere in the archive's bytes")
	}
	if got := users(t, out); len(got) != 1 || got[0] != "alice" {
		t.Errorf("the archived auth.db has users %v; want alice", got)
	}
}

func TestRestoreOutpost_PutsItBackAndKeepsWhatWasThere(t *testing.T) {
	a := outpostHome(t)
	made := backupOutpostOf(t, a)

	// Things change after the backup.
	s, err := auth.Open(filepath.Join(a.home, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddUser(auth.User{Username: "bob"}, ""); err != nil {
		t.Fatal(err)
	}
	s.Close()
	const newKey = "tskey-auth-notreal-1111"
	for name, body := range map[string]string{
		"secrets.key": "key-v2",
		"config.toml": "[tailscale]\nauth_key = \"" + newKey + "\"\n",
	} {
		if err := os.WriteFile(filepath.Join(a.home, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(a.servicesDir(), "alpha.toml")); err != nil {
		t.Fatal(err)
	}

	out, _, err := runCLI(t, a.home, "restore", "--outpost", made.Timestamp)
	if err != nil {
		t.Fatalf("restore --outpost: %v\n%s", err, out)
	}
	if got := users(t, a.home); len(got) != 1 || got[0] != "alice" {
		t.Errorf("users after the restore: %v; want alice alone", got)
	}
	if b, _ := os.ReadFile(filepath.Join(a.home, "secrets.key")); string(b) != "key-v1" {
		t.Errorf("secrets.key is %q; want key-v1", b)
	}
	if _, err := os.Stat(filepath.Join(a.servicesDir(), "alpha.toml")); err != nil {
		t.Errorf("the manifest wasn't put back: %v", err)
	}
	// The key in use stays, so the nodes can still sign in.
	if b, _ := os.ReadFile(filepath.Join(a.home, "config.toml")); !strings.Contains(string(b), newKey) {
		t.Errorf("config.toml lost the current auth key:\n%s", b)
	}
	if strings.Contains(out, "doesn't hold the Tailscale auth key") {
		t.Errorf("told to set a key it kept:\n%s", out)
	}

	// What was replaced is kept.
	replaced, _ := filepath.Glob(filepath.Join(a.backupsDir(), manifest.OutpostArchiveName, "replaced-*"))
	if len(replaced) != 1 {
		t.Fatalf("replaced dirs: %v", replaced)
	}
	if b, _ := os.ReadFile(filepath.Join(replaced[0], "secrets.key")); string(b) != "key-v2" {
		t.Errorf("the replaced secrets.key is %q; want key-v2", b)
	}
	if got := users(t, replaced[0]); len(got) != 2 {
		t.Errorf("the replaced auth.db has users %v; want alice and bob", got)
	}
	if !strings.Contains(out, "sign-ins and access tokens made since are gone") {
		t.Errorf("the restore didn't say what goes back in time:\n%s", out)
	}
	if left, _ := filepath.Glob(filepath.Join(a.home, ".outpost-restore-*")); len(left) != 0 {
		t.Errorf("staging left behind: %v", left)
	}
}

// On a new machine there's no key to keep, and the restore says to set one.
func TestRestoreOutpost_OnAHomeWithNoKey(t *testing.T) {
	a := outpostHome(t)
	made := backupOutpostOf(t, a)
	if err := os.Remove(a.configPath()); err != nil {
		t.Fatal(err)
	}
	out, _, err := runCLI(t, a.home, "restore", "--outpost", made.Timestamp)
	if err != nil {
		t.Fatalf("restore --outpost: %v\n%s", err, out)
	}
	if !strings.Contains(out, "doesn't hold the Tailscale auth key") {
		t.Errorf("didn't say to set the key again:\n%s", out)
	}
	if b, _ := os.ReadFile(a.configPath()); strings.Contains(string(b), fakeKey) || !strings.Contains(string(b), "[tailscale]") {
		t.Errorf("restored config.toml:\n%s", b)
	}
}

func TestRestoreOutpost_RefusesWhileTheDaemonRuns(t *testing.T) {
	a := outpostHome(t)
	backupOutpostOf(t, a)
	runDaemon(t, a.home)
	if _, _, err := runCLI(t, a.home, "restore", "--outpost"); err == nil || !strings.Contains(err.Error(), "daemon is running") {
		t.Errorf("restore --outpost with the daemon up: %v", err)
	}
}

func TestRestoreOutpost_RefusesADamagedArchive(t *testing.T) {
	a := outpostHome(t)
	made := backupOutpostOf(t, a)
	body, _ := os.ReadFile(made.Path)
	body[len(body)/2] ^= 0xff
	if err := os.WriteFile(made.Path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, a.home, "restore", "--outpost"); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("restore --outpost from a damaged archive: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(a.home, "secrets.key")); string(b) != "key-v1" {
		t.Errorf("secrets.key changed: %q", b)
	}
}
