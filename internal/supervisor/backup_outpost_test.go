package supervisor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/sroberts/outpost/internal/backup"
	"github.com/sroberts/outpost/internal/manifest"
)

// A full backup includes the daemon's own data, last, and that archive
// keeps backup.OutpostPolicy's number whatever the apps' policy is.
func TestBackupAll_IncludesTheDaemonsOwnData(t *testing.T) {
	h, _ := runningHarness(t)
	h.sup.retention = &backup.Policy{Last: 30}
	staged := 0
	h.sup.outpostFiles = func(dir string) error {
		staged++
		return os.WriteFile(filepath.Join(dir, "auth.db"), []byte("copy"), 0o600)
	}
	h.writeManifest("alpha", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	oldArchives(t, h, manifest.OutpostArchiveName, 10)
	ctx := context.Background()

	made, err := h.sup.BackupAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(made) != 2 || made[0].Service != "alpha" || made[1].Service != manifest.OutpostArchiveName {
		t.Fatalf("backed up %+v; want alpha, then %s", made, manifest.OutpostArchiveName)
	}
	if staged != 1 {
		t.Errorf("staged %d times", staged)
	}
	left, _ := h.sup.ListBackups(ctx, manifest.OutpostArchiveName)
	if len(left) != backup.OutpostPolicy.Last || left[0].Timestamp != made[1].Timestamp {
		t.Errorf("%d daemon archives kept, newest %s; want %d, starting with the new one", len(left), left[0].Timestamp, backup.OutpostPolicy.Last)
	}
	if v := backup.Verify(made[1]); v.Verdict != backup.VerdictOK {
		t.Errorf("daemon archive verified as %s: %s", v.Verdict, v.Detail)
	}
	if entries, _ := filepath.Glob(filepath.Join(h.sup.backupDir, ".outpost-staging-*")); len(entries) != 0 {
		t.Errorf("staging left behind: %v", entries)
	}

	verified, err := h.sup.VerifyBackups(ctx, manifest.OutpostArchiveName)
	if err != nil || len(verified) != len(left) {
		t.Errorf("verifying the daemon's archives: %d results, %v", len(verified), err)
	}

	if _, err := h.sup.Restore(ctx, manifest.OutpostArchiveName, ""); err == nil {
		t.Error("the daemon restored its own data under itself")
	}
}

// A daemon that can't stage its data leaves it out of a full backup rather
// than failing it.
func TestBackupAll_WithoutOutpostFiles(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	made, err := h.sup.BackupAll(context.Background())
	if err != nil || len(made) != 1 {
		t.Errorf("backed up %+v, %v; want alpha alone", made, err)
	}
}

// A staging failure fails that backup and leaves no archive behind.
func TestBackupOutpost_StagingFails(t *testing.T) {
	h, _ := runningHarness(t)
	h.sup.outpostFiles = func(string) error { return os.ErrPermission }
	if _, err := h.sup.Backup(context.Background(), manifest.OutpostArchiveName); err == nil {
		t.Fatal("backup succeeded")
	}
	if left, _ := h.sup.ListBackups(context.Background(), manifest.OutpostArchiveName); len(left) != 0 {
		t.Errorf("archives after a failed backup: %+v", left)
	}
}
