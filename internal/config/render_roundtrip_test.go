package config

import (
	"path/filepath"
	"reflect"
	"testing"
)

// Saving the file keeps every section it read. Save writes the file from
// scratch, so a section Render leaves out is lost the next time anything,
// such as `outpost config --tailscale on`, saves a change.
func TestSave_KeepsLogAndBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	last, weekly := 3, 0
	in := Defaults()
	in.Log = Log{Level: "debug", Format: "json", Levels: map[string]string{"gateway": "warn", "ai": "debug"}}
	in.Backup = Backup{KeepLast: &last, KeepWeekly: &weekly}
	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Log, in.Log) {
		t.Errorf("[log] after a save: %+v; want %+v", out.Log, in.Log)
	}
	if out.Backup.KeepLast == nil || *out.Backup.KeepLast != 3 || out.Backup.KeepWeekly == nil || *out.Backup.KeepWeekly != 0 || out.Backup.KeepMonthly != nil {
		t.Errorf("[backup] after a save: %+v", out.Backup)
	}
	if out.Fingerprint() != in.Fingerprint() {
		t.Error("a save changed what the file means")
	}
}
