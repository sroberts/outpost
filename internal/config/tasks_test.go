package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestTasks_Users(t *testing.T) {
	if err := (Config{Tasks: Tasks{Users: "admin"}}).Validate(); err == nil {
		t.Error(`users = "admin" was taken`)
	}
	for _, c := range []struct {
		users        string
		admin, allow bool
	}{{"", false, true}, {"all", false, true}, {"admins", false, false}, {"admins", true, true}} {
		s := Tasks{Users: c.users}
		if err := s.validate(); err != nil {
			t.Errorf("users = %q: %v", c.users, err)
		}
		if got := s.Allows(c.admin); got != c.allow {
			t.Errorf("users = %q, admin %v: allowed %v", c.users, c.admin, got)
		}
	}
}

func TestTasks_RenderRoundTrips(t *testing.T) {
	if strings.Contains(Defaults().Render(), "[tasks]") {
		t.Error("[tasks] written when unset")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	c := Defaults()
	c.Tasks.Users = TasksForAdmins
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Tasks != c.Tasks {
		t.Errorf("loaded %+v, saved %+v", got.Tasks, c.Tasks)
	}
	if got.Fingerprint() == Defaults().Fingerprint() {
		t.Error("limiting tasks to admins didn't change the fingerprint")
	}
	c.Tasks.Users = TasksForAll
	if c.Fingerprint() != Defaults().Fingerprint() {
		t.Error("writing out the default changed the fingerprint")
	}
}
