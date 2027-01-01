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

func (h *harness) events(ctx context.Context, name string) []EventRecord {
	h.t.Helper()
	es, err := h.sup.Events(ctx, name, 100)
	if err != nil {
		h.t.Fatal(err)
	}
	return es
}

func TestRestoreTo_UnpacksWithoutTouchingTheService(t *testing.T) {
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

	dir := filepath.Join(t.TempDir(), "copy")
	got, note, err := h.sup.RestoreTo(ctx, "alpha", "", dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Timestamp != made.Timestamp || note != "" {
		t.Errorf("unpacked %s (note %q); want %s with no note", got.Timestamp, note, made.Timestamp)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "data.txt")); string(b) != "v1" {
		t.Errorf("the copy holds %q; want the backup's v1", b)
	}
	if b, _ := os.ReadFile(filepath.Join(h.dir, "data", "alpha", "data.txt")); string(b) != "v2" {
		t.Errorf("alpha's own storage is %q; want it left at v2", b)
	}
	// Nothing about a restore in alpha's feed. Its feed can still change:
	// the backup above restarted it, and that start may log at any moment.
	for _, e := range h.events(ctx, "alpha") {
		if e.Kind == state.EventRestore || strings.Contains(e.Message, "restor") || strings.Contains(e.Message, "unpack") {
			t.Errorf("restoring elsewhere put %+v in alpha's feed; it shouldn't touch alpha", e)
		}
	}

	// An empty directory that already exists is fine too.
	empty := t.TempDir()
	if _, _, err := h.sup.RestoreTo(ctx, "alpha", made.Timestamp, empty); err != nil {
		t.Errorf("into an existing empty directory: %v", err)
	}
}

func TestRestoreTo_Refuses(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	ctx := context.Background()
	if _, err := h.sup.Backup(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ what, name, dir, want string }{
		{"a directory with something in it", "alpha", full, "isn't empty"},
		{"a relative path", "alpha", "copy", "absolute"},
		{"the service's own storage", "alpha", filepath.Join(h.dir, "data", "alpha", "sub"), "storage"},
		{"a directory holding its storage", "alpha", filepath.Join(h.dir, "data"), "storage"},
		{"the backups directory", "alpha", filepath.Join(h.sup.backupDir, "x"), "backups"},
		{"a name that's a path", "../alpha", filepath.Join(t.TempDir(), "c"), "isn't a service name"},
		{"a service with no backups", "nope", filepath.Join(t.TempDir(), "c"), "no backups"},
	} {
		if _, _, err := h.sup.RestoreTo(ctx, c.name, "", c.dir); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v; want an error saying %q", c.what, err, c.want)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(full, "x")); string(b) != "x" {
		t.Error("a refused restore changed the directory")
	}
}

func TestRestoreTo_RefusesADamagedArchive(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	made, err := h.sup.Backup(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	damage(t, made.Path)
	dir := filepath.Join(t.TempDir(), "copy")
	if _, _, err := h.sup.RestoreTo(context.Background(), "alpha", "", dir); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("restoring a damaged archive elsewhere: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("a refused restore made %s", dir)
	}
}

// A service that's gone still has its backups, and they can still be read.
func TestRestoreTo_AServiceNoLongerDeclared(t *testing.T) {
	h, _ := runningHarness(t)
	storage := t.TempDir()
	if err := os.WriteFile(filepath.Join(storage, "old.txt"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := backup.CreateWithSidecar(storage, backup.ArchivePath(h.sup.backupDir, "gone", time.Date(2026, 1, 1, 3, 0, 0, 0, time.UTC)), backup.Meta{Service: "gone"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "copy")
	if _, _, err := h.sup.RestoreTo(context.Background(), "gone", "", dir); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "old.txt")); string(b) != "kept" {
		t.Errorf("got %q", b)
	}
}
