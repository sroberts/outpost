package gateway

import (
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/supervisor"
)

// An admin sees when scheduled backups look overdue, and the Back up prompt
// says when the app was last backed up. A user who isn't an admin sees
// neither.
func TestCatalog_ShowsBackupsToAnAdmin(t *testing.T) {
	h := newHarness(t)
	h.g.control = &fakeControl{}
	t.Cleanup(h.opsSettled)
	h.withServices(
		supervisor.ServiceStatus{Name: "yarr", Status: "running", Desired: "running", Title: "Yarr",
			LastBackup: time.Now().Add(-3 * 24 * time.Hour), LastBackupSize: 42 << 20,
			BackupOverdue: "last backed up 3 days ago, though backups are scheduled daily"},
		supervisor.ServiceStatus{Name: "notes", Status: "running", Desired: "running", Title: "Notes"},
	)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "alice"})

	admin := body(t, h.login(h.client(true), "root", "", "/"))
	yarr := rowOf(t, admin, "yarr")
	for _, want := range []string{
		`<span class="tag overdue" title="last backed up 3 days ago, though backups are scheduled daily">Backup overdue</span>`,
		"Last backed up 3 days ago (44 MB).",
	} {
		if !strings.Contains(yarr, want) {
			t.Errorf("yarr's row lacks %q:\n%s", want, yarr)
		}
	}
	notes := rowOf(t, admin, "notes")
	if strings.Contains(notes, "overdue") || !strings.Contains(notes, "It hasn&#39;t been backed up yet.") {
		t.Errorf("notes's row:\n%s", notes)
	}

	user := body(t, h.login(h.client(true), "alice", "", "/"))
	if strings.Contains(rowOf(t, user, "yarr"), "overdue") {
		t.Error("a user who isn't an admin is told backups are overdue")
	}
}
