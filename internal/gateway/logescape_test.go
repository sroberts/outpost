package gateway

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
)

// A request's path is the client's, and Go hands it over decoded, so %1b
// arrives as a real escape. The daemon log's message is written as it is, so
// the funnel line must not carry one to whoever reads the log in a terminal.
func TestPublic_LogLineEscapesThePath(t *testing.T) {
	h, pub := publicHarness(t)
	var (
		mu    sync.Mutex
		lines []string
	)
	h.g.logf = func(format string, v ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(format, v...))
		mu.Unlock()
	}
	// An OSC 52 write to the reader's clipboard, and a bell.
	resp := funnelSend(t, pub, http.MethodGet, "tasking.tail.ts.net", "/x%1b%5d52%3bc%3bZXZpbA%3d%3d%07%9b", nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d", resp.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, l := range lines {
		if !strings.Contains(l, "gateway: funnel:") {
			continue
		}
		found = true
		if strings.ContainsAny(l, "\x1b\x07") || strings.Contains(l, "\x9b") {
			t.Errorf("the funnel line carries a control character: %q", l)
		}
		if !strings.Contains(l, `/x\x1b]52;c;ZXZpbA==\x07`) {
			t.Errorf("the funnel line doesn't show the path escaped: %q", l)
		}
	}
	if !found {
		t.Fatalf("no funnel line in %q", lines)
	}
}

// A token made for the internet reaches one app's MCP endpoint and nothing of
// the portal's, the capabilities document included, as on the logs API.
func TestCapabilities_InternetTokenIsRefused(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "alice"})
	secret, _, err := h.store.CreateInternetAccessToken("alice", "net", "yarr", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	assertRefused(t, h.send(http.MethodGet, portal+capabilitiesPath, bearer(secret)))
}
