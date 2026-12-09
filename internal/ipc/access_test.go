package ipc

import (
	"context"
	"strings"
	"testing"
)

// allowExposure is fakeExposure that can set who opens an app too.
type allowExposure struct{ *fakeExposure }

func (f allowExposure) SetAllow(_ context.Context, service string, allow []string, by string) error {
	f.note("allow " + service + " [" + strings.Join(allow, ",") + "] by " + by)
	return nil
}
func (f allowExposure) ResetAllow(_ context.Context, service, by string) error {
	f.note("allow-reset " + service)
	return nil
}

func TestAccess_SetEveryoneAndReset(t *testing.T) {
	f := allowExposure{&fakeExposure{}}
	c := extrasDaemon(t, nil, f)
	if msg, err := c.AccessAllow("sous", []string{"jo", "group:family"}); err != nil || !strings.Contains(msg, "let only jo, group:family open sous") {
		t.Fatalf("allow = %q, %v", msg, err)
	}
	if msg, err := c.AccessEveryone("sous"); err != nil || !strings.Contains(msg, "let everyone open sous") {
		t.Fatalf("everyone = %q, %v", msg, err)
	}
	if _, err := c.AccessReset("sous"); err != nil {
		t.Fatal(err)
	}
	want := "allow sous [jo,group:family] by " + cliUser + "|allow sous [] by " + cliUser + "|allow-reset sous"
	if got := strings.Join(f.log, "|"); got != want {
		t.Errorf("log %q", got)
	}
}

// An empty list without --everyone is refused, not read as everyone.
func TestAccess_EmptyListIsRefused(t *testing.T) {
	f := allowExposure{&fakeExposure{}}
	c := extrasDaemon(t, nil, f)
	if _, err := c.AccessAllow("sous", nil); err == nil || !strings.Contains(err.Error(), "--everyone") {
		t.Errorf("empty allow = %v", err)
	}
	if len(f.log) != 0 {
		t.Errorf("log %q", f.log)
	}
}

// A daemon whose exposure can't set it says so.
func TestAccess_NotOffered(t *testing.T) {
	c := extrasDaemon(t, nil, &fakeExposure{})
	if _, err := c.AccessEveryone("sous"); err == nil || !strings.Contains(err.Error(), "can't set who may open") {
		t.Errorf("err = %v", err)
	}
}
