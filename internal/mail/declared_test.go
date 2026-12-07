package mail

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// A manifest lets an app send; an admin's decision either way wins over it,
// and resetting the decision hands it back to the manifest.
func TestDeclaredSenders(t *testing.T) {
	h := newHarness(t, "yarr", "sous")
	s := h.svc
	if s.CanSend("yarr") {
		t.Fatal("yarr may send before anything allowed it")
	}
	s.SetDeclaredSenders(map[string]bool{"yarr": true})
	if !s.CanSend("yarr") || !s.SendFromManifest("yarr") || s.CanSend("sous") {
		t.Errorf("declared: yarr %v (from manifest %v), sous %v", s.CanSend("yarr"), s.SendFromManifest("yarr"), s.CanSend("sous"))
	}
	if err := s.SetSend("yarr", false, "admin"); err != nil {
		t.Fatal(err)
	}
	if s.CanSend("yarr") || s.SendFromManifest("yarr") {
		t.Error("the admin's stop didn't win over the manifest")
	}
	s.SetDeclaredSenders(map[string]bool{"yarr": true})
	if s.CanSend("yarr") {
		t.Error("the next apply undid the admin's stop")
	}
	if err := s.SetSend("sous", true, "admin"); err != nil {
		t.Fatal(err)
	}
	s.SetDeclaredSenders(map[string]bool{})
	if !s.CanSend("sous") {
		t.Error("an admin's allow went when no manifest asked")
	}
	if err := s.ResetSend("yarr", "admin"); err != nil {
		t.Fatal(err)
	}
	s.SetDeclaredSenders(map[string]bool{"yarr": true})
	if !s.CanSend("yarr") || !s.SendFromManifest("yarr") {
		t.Error("after a reset, the manifest doesn't decide")
	}
}

// A mail.db from before manifests could let an app send keeps every app it
// let send.
func TestSendersFromBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mail.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE senders (service TEXT PRIMARY KEY, updated_at INTEGER NOT NULL, updated_by TEXT NOT NULL);
		INSERT INTO senders VALUES ('yarr', 1, 'admin');`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close() // written; Open reads it next
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.db.Close() })
	if !st.canSend("yarr") || st.sendFromManifest("yarr") {
		t.Error("an app an older daemon let send lost it, or reads as its manifest's")
	}
}
