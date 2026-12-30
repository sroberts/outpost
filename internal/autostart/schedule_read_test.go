package autostart

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func schedules() []BackupSchedule {
	base := Config{Label: DefaultLabel, Binary: "/opt/out post/outpost", Home: "/home/me/.outpost 100%"}
	return []BackupSchedule{
		{Config: base, Cadence: Hourly, Minute: 17},
		{Config: base, Cadence: Daily, Hour: 3, Minute: 5},
		{Config: base, Cadence: Weekly, Hour: 4, Minute: 30, Service: "yarr"},
	}
}

func sameSchedule(t *testing.T, got, want BackupSchedule) {
	t.Helper()
	if got.Cadence != want.Cadence || got.Minute != want.Minute || got.Service != want.Service ||
		got.Binary != want.Binary || got.Home != want.Home || (want.Cadence != Hourly && got.Hour != want.Hour) {
		t.Errorf("read back %+v; wrote %+v", got, want)
	}
}

// What RenderBackup writes reads back as the same schedule.
func TestParseLaunchdBackup_RoundTrips(t *testing.T) {
	for _, want := range schedules() {
		body, err := launchd{}.RenderBackup(want)
		if err != nil {
			t.Fatal(err)
		}
		got, err := parseLaunchdBackup(body)
		if err != nil {
			t.Fatalf("%s: %v\n%s", want.Cadence, err, body)
		}
		sameSchedule(t, got, want)
	}
}

func TestParseSystemdBackup_RoundTrips(t *testing.T) {
	for _, want := range schedules() {
		timer, err := systemd{}.RenderBackupTimer(want)
		if err != nil {
			t.Fatal(err)
		}
		service, err := systemd{}.RenderBackup(want)
		if err != nil {
			t.Fatal(err)
		}
		got, err := parseSystemdBackup(timer, service)
		if err != nil {
			t.Fatalf("%s: %v\n%s\n%s", want.Cadence, err, timer, service)
		}
		sameSchedule(t, got, want)
	}
}

func TestReadBackupSchedules_FindsWhatWasWritten(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	label := "com.example.outpost-test"
	for _, goos := range []string{"darwin", "linux"} {
		if got, err := ReadBackupSchedules(goos, label); err != nil || len(got) != 0 {
			t.Errorf("%s with nothing installed: %+v, %v", goos, got, err)
		}
		want := BackupSchedule{Config: Config{Label: label, Binary: "/bin/outpost", Home: "/h"}, Cadence: Daily, Hour: 2, Minute: 0}
		if _, err := WriteBackupUnits(goos, want); err != nil {
			t.Fatal(err)
		}
		got, err := ReadBackupSchedules(goos, label)
		if err != nil || len(got) != 1 {
			t.Fatalf("%s: %+v, %v", goos, got, err)
		}
		sameSchedule(t, got[0], want)
	}
	// Something else in the file's place isn't mistaken for a schedule.
	path, _ := launchd{}.BackupUnitPath(BackupSchedule{Config: Config{Label: label}})
	if err := os.WriteFile(path, []byte("not a plist"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadBackupSchedules("darwin", label); err != nil || len(got) != 0 {
		t.Errorf("a file that isn't ours: %+v, %v", got, err)
	}
}

func TestCadenceEvery(t *testing.T) {
	if Hourly.Every() != time.Hour || Daily.Every() != 24*time.Hour || Weekly.Every() != 7*24*time.Hour {
		t.Error("cadence intervals")
	}
}
