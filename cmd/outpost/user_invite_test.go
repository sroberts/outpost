package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/gateway"
	"github.com/sroberts/outpost/internal/ipc"
	"github.com/sroberts/outpost/internal/runtime"
	"github.com/sroberts/outpost/internal/state"
	"github.com/sroberts/outpost/internal/supervisor"
)

type statusOnly struct{ st gateway.Status }

func (s statusOnly) Status() gateway.Status { return s.st }

// inviteDaemon is userDaemon with a gateway, which invite and reset links
// open a page on.
func inviteDaemon(t *testing.T) (string, *auth.Store) {
	t.Helper()
	home, err := os.MkdirTemp("", "op")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	store, err := state.Open(filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	sup, err := supervisor.New(supervisor.Options{
		ServicesDir:    filepath.Join(home, "services"),
		Store:          store,
		ProcessRuntime: &runtime.ProcessRuntime{LogDir: filepath.Join(home, "logs")},
	})
	if err != nil {
		t.Fatal(err)
	}
	as, err := auth.Open(filepath.Join(home, "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { as.Close() })
	as.Params = auth.Params{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	srv, err := ipc.Listen(filepath.Join(home, "outpost.sock"), sup, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.UseAuth(as)
	srv.UseGateway(statusOnly{gateway.Status{PublicURL: "https://outpost.example"}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx) }()
	t.Cleanup(func() { cancel(); srv.Close(); <-done })
	return home, as
}

func TestUserCLI_InviteResetEdit(t *testing.T) {
	home, as := inviteDaemon(t)

	out, _, err := runCLI(t, home, "user", "invite", "jo", "--display-name", "Jo", "--group", "family")
	if err != nil {
		t.Fatalf("user invite: %v", err)
	}
	if !strings.Contains(out, "invite link for jo") || !strings.Contains(out, "\n  https://outpost.example/welcome?t=") || !strings.Contains(out, "It expires") {
		t.Errorf("user invite output:\n%s", out)
	}
	list, _, err := runCLI(t, home, "user", "list")
	if err != nil || !strings.Contains(list, "invited") {
		t.Errorf("user list after an invite:\n%s (%v)", list, err)
	}

	if err := as.SetPassword("jo", cliPassword); err != nil {
		t.Fatal(err)
	}
	out, _, err = runCLI(t, home, "user", "reset", "jo")
	if err != nil || !strings.Contains(out, "https://outpost.example/reset?t=") {
		t.Errorf("user reset:\n%s (%v)", out, err)
	}
	if _, err := as.Authenticate("jo", cliPassword); err != nil {
		t.Errorf("making a reset link changed the password: %v", err)
	}

	if err := as.SetProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCLI(t, home, "user", "edit", "jo", "--display-name", "Joanna"); err != nil {
		t.Fatalf("user edit: %v", err)
	}
	if u, _ := as.GetUser("jo"); u.DisplayName != "Joanna" || u.Email != "jo@example.com" {
		t.Errorf("--display-name alone: %+v", u)
	}
	if _, _, err := runCLI(t, home, "user", "edit", "jo", "--email", ""); err != nil {
		t.Fatalf("user edit --email '': %v", err)
	}
	if u, _ := as.GetUser("jo"); u.Email != "" || u.DisplayName != "Joanna" {
		t.Errorf("--email '' should clear only the email: %+v", u)
	}
	if _, _, err := runCLI(t, home, "user", "edit", "jo"); err == nil {
		t.Error("user edit with no flags was accepted")
	}
}
