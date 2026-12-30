package backup

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSummarize(t *testing.T) {
	root := t.TempDir()
	if s, err := Summarize(root, "none"); err != nil || s.Count != 0 || !s.Newest.IsZero() {
		t.Errorf("no backups: %+v, %v", s, err)
	}
	dir := filepath.Join(root, "svc")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	for i, body := range []string{"a", "bbb", "cc"} {
		if err := os.WriteFile(ArchivePath(root, "svc", at.AddDate(0, 0, i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Not archives: a sidecar and a stray file.
	for _, n := range []string{"2026-12-03T03-00-00.json", "notes.tar.gz"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("xxxxxxxx"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, err := Summarize(root, "svc")
	if err != nil {
		t.Fatal(err)
	}
	if s.Count != 3 || s.Total != 6 || !s.Newest.Equal(at.AddDate(0, 0, 2)) || s.NewestSize != 2 {
		t.Errorf("%+v", s)
	}
}
