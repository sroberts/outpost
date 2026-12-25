package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/backup"
)

// oldArchives puts n archives for name in the backup directory, a day apart
// and long before now, as earlier backups would have.
func oldArchives(t *testing.T, h *harness, name string, n int) {
	t.Helper()
	dir := filepath.Join(h.sup.backupDir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)
	for i := range n {
		p := backup.ArchivePath(h.sup.backupDir, name, start.AddDate(0, 0, i))
		if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// With a policy, each backup prunes that service's older archives after
// writing its own.
func TestBackup_PrunesByTheRetentionPolicy(t *testing.T) {
	h, _ := runningHarness(t)
	h.sup.retention = &backup.Policy{Last: 2}
	h.writeManifest("alpha", "")
	h.writeManifest("beta", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	oldArchives(t, h, "alpha", 5)
	oldArchives(t, h, "beta", 5)

	made, err := h.sup.Backup(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	left, _ := h.sup.ListBackups(context.Background(), "alpha")
	if len(left) != 2 || left[0].Timestamp != made.Timestamp {
		t.Errorf("alpha kept %d archives, newest %+v; want 2, starting with the one just made (%s)", len(left), left, made.Timestamp)
	}
	if beta, _ := h.sup.ListBackups(context.Background(), "beta"); len(beta) != 5 {
		t.Errorf("backing up alpha pruned beta: %d left of 5", len(beta))
	}
}

// Without a policy, a backup removes nothing: an existing install opts in.
func TestBackup_WithoutAPolicyKeepsEverything(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	oldArchives(t, h, "alpha", 5)

	if _, err := h.sup.Backup(context.Background(), "alpha"); err != nil {
		t.Fatal(err)
	}
	if left, _ := h.sup.ListBackups(context.Background(), "alpha"); len(left) != 6 {
		t.Errorf("%d archives after a backup with no policy; want all 6", len(left))
	}
}

func TestPruneBackups_DryRunThenForReal(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.writeManifest("beta", "")
	h.apply()
	oldArchives(t, h, "alpha", 4)
	oldArchives(t, h, "beta", 1)
	ctx := context.Background()
	policy := backup.Policy{Last: 1}

	dry, err := h.sup.PruneBackups(ctx, "", policy, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(dry) != 2 {
		t.Fatalf("pruned %d services; want both", len(dry))
	}
	if left, _ := h.sup.ListBackups(ctx, "alpha"); len(left) != 4 {
		t.Errorf("a dry run left %d of alpha's 4", len(left))
	}

	got, err := h.sup.PruneBackups(ctx, "", policy, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range got {
		want := map[string]int{"alpha": 3, "beta": 0}[p.Service]
		if len(p.Removed) != want || p.Kept != 1 {
			t.Errorf("%s: removed %d, kept %d; want %d removed and 1 kept", p.Service, len(p.Removed), p.Kept, want)
		}
	}

	if _, err := h.sup.PruneBackups(ctx, "nope", policy, false); err == nil {
		t.Error("pruning an unknown service: want an error")
	}
}
