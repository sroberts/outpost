package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestStageOutpost_TakesTasks(t *testing.T) {
	a := &app{home: t.TempDir(), out: io.Discard, err: io.Discard}
	none := t.TempDir()
	if err := a.stageOutpost(none); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(none, "tasks")); !os.IsNotExist(err) {
		t.Errorf("with no tasks: %v", err)
	}

	if err := os.Mkdir(a.tasksDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.tasksDir(), "plan.toml"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := a.stageOutpost(dir); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "tasks", "plan.toml")); err != nil || string(b) != "x" {
		t.Errorf("staged %q, %v", b, err)
	}
}
