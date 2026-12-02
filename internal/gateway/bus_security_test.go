package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Every way to change the bus is refused without an admin, and a cookie or a
// cross-site form can't be the way in.
func TestGateway_BusMutationsRefused(t *testing.T) {
	h, fb := busHarness(t)
	portal := h.g.portalOrigin
	admin := h.client(false)
	h.login(admin, "root", "", "/")
	user := h.client(false)
	h.login(user, "alice", "", "/")

	// The JSON API takes a token for POSTs, never the session cookie.
	for _, p := range []string{busAPIPublishPath, busAPIDLQReplay} {
		req, _ := http.NewRequest(http.MethodPost, portal+p, strings.NewReader(`{"subject":"outpost.a.b.c","id":"dlq-1"}`))
		req.Header.Set("Origin", portal)
		resp, err := admin.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("cookie POST %s = %d, want 401", p, resp.StatusCode)
		}
	}

	form := func(c *http.Client, origin string, v url.Values) int {
		req, _ := http.NewRequest(http.MethodPost, portal+busPagePath, strings.NewReader(v.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	publish := url.Values{"action": {"publish"}, "pub_subject": {"outpost.a.b.c"}}
	replay := url.Values{"action": {"replay"}, "id": {"dlq-1"}}
	for _, v := range []url.Values{publish, replay} {
		if got := form(admin, "https://evil.example", v); got != http.StatusForbidden {
			t.Errorf("cross-site %s = %d, want 403", v.Get("action"), got)
		}
		if got := form(user, portal, v); got != http.StatusForbidden {
			t.Errorf("non-admin %s = %d, want 403", v.Get("action"), got)
		}
	}
	if len(fb.published) != 0 || len(fb.replayed) != 0 {
		t.Fatalf("refused requests reached the bus: published=%v replayed=%v", fb.published, fb.replayed)
	}
}

// The tail endpoint holds its subject to outpost.* before it streams.
func TestGateway_BusTailRejectsBadSubjects(t *testing.T) {
	h, _ := busHarness(t)
	tok, _, err := h.g.auth.CreateAccessToken("root", "cli", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, subj := range []string{"$SYS.>", ">", "outpost.a b", "outpost.>.x"} {
		resp := h.send(http.MethodGet, h.g.portalOrigin+busAPITailPath+"?subject="+url.QueryEscape(subj), http.Header{"Authorization": {"Bearer " + tok}})
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("tail %q = %d, want 400", subj, resp.StatusCode)
		}
	}
}

// What an app puts in an event is escaped on the /bus page.
func TestGateway_BusPageEscapesEventContent(t *testing.T) {
	h, fb := busHarness(t)
	fb.events[0].Subject = `outpost.x.<img src=x onerror=alert(1)>.y`
	fb.events[0].Event.OutpostUser = `<script>alert(2)</script>`
	fb.events[0].Event.Data = json.RawMessage(`{"a":"</code><script>alert(3)</script>"}`)
	admin := h.client(false)
	h.login(admin, "root", "", "/")
	resp, err := admin.Get(h.g.portalOrigin + busPagePath)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	for _, raw := range []string{"<img src=x", "<script>alert(2)", "<script>alert(3)"} {
		if strings.Contains(string(body), raw) {
			t.Errorf("/bus served %q unescaped", raw)
		}
	}
}

// With the bus on and no log source, the log tools answer as unknown rather
// than reaching a nil LogSource.
func TestGateway_OwnMCPBusOnlyHasNoLogTools(t *testing.T) {
	h, _ := busHarness(t)
	h.g.logs = nil
	tok, _, err := h.g.auth.CreateAccessToken("root", "mcp", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, h.g.portalOrigin+ownMCPPath,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_logs","arguments":{}}}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := h.client(false).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Error *struct{ Message string } `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("status %d: %v", resp.StatusCode, err)
	}
	if out.Error == nil || !strings.Contains(out.Error.Message, "unknown tool") {
		t.Fatalf("read_logs without logs = %+v", out.Error)
	}
}
