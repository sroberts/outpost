package supervisor

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestStatus_ShowsTheLastBackup(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.apply()
	seed(t, h, "alpha", "data.txt", "v1")
	ctx := context.Background()

	st, err := h.sup.Status(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if !st.LastBackup.IsZero() || st.Backups != 0 || st.BackupOverdue != "" {
		t.Errorf("before any backup: %+v", st)
	}

	made, err := h.sup.Backup(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	// Seen at once, not after the cache's minute.
	st, _ = h.sup.Status(ctx, "alpha")
	if st.Backups != 1 || st.LastBackupSize != made.Size || st.LastBackup.Format(time.RFC3339) != made.CreatedAt.Format(time.RFC3339) {
		t.Errorf("after a backup: %+v; made %+v", st, made)
	}
	if st.BackupsSize != made.Size {
		t.Errorf("backups size %d; want %d", st.BackupsSize, made.Size)
	}
}

func TestStatus_SaysWhenScheduledBackupsAreOverdue(t *testing.T) {
	h, _ := runningHarness(t)
	h.writeManifest("alpha", "")
	h.writeManifest("beta", "")
	h.apply()
	ctx := context.Background()
	h.sup.backupSched = func() (time.Duration, string) { return 24 * time.Hour, "" }

	st, _ := h.sup.Status(ctx, "alpha")
	if !strings.Contains(st.BackupOverdue, "never backed up") {
		t.Errorf("scheduled and never backed up: %q", st.BackupOverdue)
	}
	oldArchives(t, h, "alpha", 1) // 2026-01-01, long before now
	h.sup.forgetBackups("alpha")
	st, _ = h.sup.Status(ctx, "alpha")
	if !strings.Contains(st.BackupOverdue, "days ago") || !strings.Contains(st.BackupOverdue, "daily") {
		t.Errorf("scheduled daily, last backed up months ago: %q", st.BackupOverdue)
	}

	seed(t, h, "alpha", "data.txt", "v1")
	if _, err := h.sup.Backup(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	if st, _ = h.sup.Status(ctx, "alpha"); st.BackupOverdue != "" {
		t.Errorf("just backed up: %q", st.BackupOverdue)
	}
}

func TestOverdue(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	for _, c := range []struct {
		what            string
		last            time.Time
		every           time.Duration
		scheduled, name string
		want            string
	}{
		{"no schedule", time.Time{}, 0, "", "a", ""},
		{"never, scheduled", time.Time{}, day, "", "a", "never backed up"},
		{"within twice the interval", now.Add(-47 * time.Hour), day, "", "a", ""},
		{"past twice the interval", now.Add(-49 * time.Hour), day, "", "a", "2 days ago"},
		{"hourly", now.Add(-3 * time.Hour), time.Hour, "", "a", "3 hours ago, though backups are scheduled hourly"},
		{"weekly", now.Add(-15 * day), 7 * day, "", "a", "15 days ago, though backups are scheduled weekly"},
		{"a schedule for another service", time.Time{}, day, "b", "a", ""},
		{"a schedule for this service", time.Time{}, day, "a", "a", "never"},
	} {
		got := overdue(c.last, now, c.every, c.scheduled, c.name)
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q; want %q", c.what, got, c.want)
		}
	}
}
