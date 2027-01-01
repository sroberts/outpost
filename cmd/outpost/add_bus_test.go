package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/manifest"
)

const busDescriptor = `
name = "hello"

[bus]
publishes  = ["card.changed", "card.deleted"]
subscribes = ["outpost.span.block.done"]
`

// `add` carries the release's [bus] into the manifest, and says what that
// grants, subscriptions included, since they read other apps' events.
func TestAdd_CarriesTheReleasesBus(t *testing.T) {
	home := t.TempDir()
	useFakeGitHub(t, fakeGitHub(t, []byte("#!/bin/sh\nexit 0\n"), busDescriptor, true))

	stdout, stderr, err := runCLI(t, home, "add", "https://github.com/o/r")
	if err != nil {
		t.Fatalf("add: %v\nstderr: %s", err, stderr)
	}
	svc, err := manifest.Load(filepath.Join(home, "services", "hello.toml"))
	if err != nil {
		t.Fatalf("manifest does not load: %v", err)
	}
	if got := strings.Join(svc.Bus.Publishes, ","); got != "card.changed,card.deleted" {
		t.Errorf("publishes = %q", got)
	}
	if got := strings.Join(svc.Bus.Subscribes, ","); got != "outpost.span.block.done" {
		t.Errorf("subscribes = %q", got)
	}
	for _, want := range []string{
		"publishes outpost.hello.card.changed, outpost.hello.card.deleted",
		"reads other apps' events on outpost.span.block.done",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
}

// A key this Outpost doesn't know is named on stderr, not silently lost.
func TestAdd_WarnsAboutKeysItDoesNotRead(t *testing.T) {
	home := t.TempDir()
	useFakeGitHub(t, fakeGitHub(t, []byte("#!/bin/sh\nexit 0\n"), helloDescriptor+"\n[queue]\ndepth = 3\n", true))

	_, stderr, err := runCLI(t, home, "add", "https://github.com/o/r")
	if err != nil {
		t.Fatalf("add: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stderr, "queue.depth") {
		t.Errorf("stderr does not name the unknown key:\n%s", stderr)
	}
}

// update never edits [bus]: it says how the release's differs and hands the
// operator the table to paste.
func TestUpdate_ReportsAChangedBusAndLeavesIt(t *testing.T) {
	home := t.TempDir()
	path := declareInstalled(t, home, "svc", []byte("old"), freePort(t), "v1.0.0")
	useFakeGitHub(t, fakeGitHub(t, []byte("new"), busDescriptor, true))

	_, stderr, err := runCLI(t, home, "update", "svc")
	if err != nil {
		t.Fatalf("update: %v\n%s", err, stderr)
	}
	svc, err := manifest.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(svc.Bus.Publishes) != 0 || len(svc.Bus.Subscribes) != 0 {
		t.Errorf("update wrote [bus] into the manifest: %+v", svc.Bus)
	}
	for _, want := range []string{
		"declares a different [bus]",
		`publishes  = ["card.changed", "card.deleted"]`,
		`subscribes = ["outpost.span.block.done"]`,
		"outpost apply",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr missing %q:\n%s", want, stderr)
		}
	}
}

// Once the manifest matches, in any order, there is nothing to say.
func TestUpdate_SaysNothingWhenTheBusMatches(t *testing.T) {
	home := t.TempDir()
	path := declareInstalled(t, home, "svc", []byte("old"), freePort(t), "v1.0.0")
	body := readFile(t, path) + "\n[bus]\npublishes = [\"card.deleted\", \"card.changed\"]\nsubscribes = [\"outpost.span.block.done\"]\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	useFakeGitHub(t, fakeGitHub(t, []byte("new"), busDescriptor, true))

	_, stderr, err := runCLI(t, home, "update", "svc")
	if err != nil {
		t.Fatalf("update: %v\n%s", err, stderr)
	}
	if strings.Contains(stderr, "[bus]") {
		t.Errorf("stderr mentions [bus] though it matches:\n%s", stderr)
	}
}
