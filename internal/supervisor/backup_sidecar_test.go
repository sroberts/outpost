package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/state"
)

// hasEvent reports whether events holds one of kind whose message contains
// text. Tests look for the entry they're about rather than at the newest,
// because the service a backup restarts can log its start a moment after.
func hasEvent(events []EventRecord, kind, text string) bool {
	for _, e := range events {
		if e.Kind == kind && strings.Contains(e.Message, text) {
			return true
		}
	}
	return false
}

func damage(t *testing.T, path string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body[len(body)/2] ^= 0xff
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestBackup_WritesASidecar(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")

	made, err := h.sup.Backup(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := backup.ReadSidecar(made.Path)
	if err != nil {
		t.Fatalf("no sidecar beside %s: %v", made.Path, err)
	}
	if sc.Service != "alpha" || sc.Outpost == "" || sc.Files != 1 || sc.Size != made.Size || sc.ArchiveSHA256 == "" {
		t.Errorf("sidecar %+v for archive %+v", sc, made)
	}
	// The harness's manifest is services/alpha.toml and its binary
	// /usr/bin/true, so both checksums can be taken.
	if sc.ManifestSHA256 == "" || sc.BinarySHA256 == "" {
		t.Errorf("sidecar is missing the app's checksums: %+v", sc)
	}
	if v := backup.Verify(made); v.Verdict != backup.VerdictOK {
		t.Errorf("the backup just made verified as %s: %s", v.Verdict, v.Detail)
	}
}

// A damaged archive is refused before the app is stopped, so its data stays
// as it was.
func TestRestore_RefusesADamagedArchive(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	ctx := context.Background()

	made, err := h.sup.Backup(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	seed(t, h, "alpha", "data.txt", "v2")
	damage(t, made.Path)

	if _, err := h.sup.Restore(ctx, "alpha", made.Timestamp); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("restoring a damaged archive: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(h.dir, "data", "alpha", "data.txt"))
	if string(got) != "v2" {
		t.Errorf("storage is %q after a refused restore; want it untouched, v2", got)
	}
	events, _ := h.sup.Events(ctx, "alpha", 20)
	if !hasEvent(events, state.EventError, "restore refused") {
		t.Errorf("the refusal isn't in the activity feed: %+v", events)
	}
}

func TestVerifyBackups_ReportsEachArchive(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.writeManifest("beta", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	seed(t, h, "beta", "data.txt", "v1")
	ctx := context.Background()

	// An archive from before sidecars, and two made now.
	old := backup.ArchivePath(h.sup.backupDir, "alpha", time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC))
	if err := backup.Create(filepath.Join(h.dir, "data", "alpha"), old); err != nil {
		t.Fatal(err)
	}
	alpha, err := h.sup.Backup(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.sup.Backup(ctx, "beta"); err != nil {
		t.Fatal(err)
	}
	damage(t, alpha.Path)

	got, err := h.sup.VerifyBackups(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	verdicts := map[string]backup.Verdict{}
	for _, v := range got {
		verdicts[v.Archive.Service+"/"+v.Archive.Timestamp] = v.Verdict
	}
	want := map[string]backup.Verdict{
		"alpha/" + alpha.Timestamp:  backup.VerdictDamaged,
		"alpha/2026-01-01T03-00-00": backup.VerdictUnchecked,
	}
	for k, v := range want {
		if verdicts[k] != v {
			t.Errorf("%s verified as %q; want %q (all: %v)", k, verdicts[k], v, verdicts)
		}
	}
	if len(got) != 3 {
		t.Errorf("%d results; want 3", len(got))
	}
	for k, v := range verdicts {
		if strings.HasPrefix(k, "beta/") && v != backup.VerdictOK {
			t.Errorf("%s verified as %s", k, v)
		}
	}

	events, _ := h.sup.Events(ctx, "alpha", 20)
	if !hasEvent(events, state.EventError, "failed verification") {
		t.Errorf("the damage isn't in alpha's activity feed: %+v", events)
	}
	if beta, _ := h.sup.Events(ctx, "beta", 20); hasEvent(beta, state.EventError, "failed verification") {
		t.Errorf("beta's good backup put an error in its feed: %+v", beta)
	}

	if one, err := h.sup.VerifyBackups(ctx, "beta"); err != nil || len(one) != 1 {
		t.Errorf("verifying beta alone: %d results, %v", len(one), err)
	}
	if _, err := h.sup.VerifyBackups(ctx, "nope"); err == nil {
		t.Error("verifying an unknown service succeeded")
	}
}
