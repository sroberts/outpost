package gateway

import (
	"net/http"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// The API changes no email, as the people MCP tools don't: an unlinked
// tailnet login is matched to a person by email, so the admin token an
// assistant holds could otherwise give a tailnet device someone's tcp
// forwards. A name still changes, and the refusal leaves everything alone.
func TestPeopleAPI_EditRefusesEmail(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "root", Admin: true})
	h.addUser(auth.User{Username: "jo"})
	tok := bearer(h.pat("root"))
	if err := h.store.SetProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}

	for _, b := range []string{
		`{"username":"jo","email":"me@tailnet.example"}`,
		`{"username":"jo","display_name":"Joanna","email":"me@tailnet.example"}`,
		`{"username":"jo","email":""}`,
	} {
		if resp := peopleAPI(h, tok, "/edit", b); resp.StatusCode != http.StatusForbidden {
			t.Errorf("edit %s = %d: %s; want 403", b, resp.StatusCode, body(t, resp))
		}
	}
	if u, _ := h.store.GetUser("jo"); u.DisplayName != "Jo" || u.Email != "jo@example.com" {
		t.Fatalf("a refused edit changed jo: %+v", u)
	}

	if resp := peopleAPI(h, tok, "/edit", `{"username":"jo","display_name":"Joanna"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("name edit = %d: %s", resp.StatusCode, body(t, resp))
	}
	if u, _ := h.store.GetUser("jo"); u.DisplayName != "Joanna" || u.Email != "jo@example.com" {
		t.Errorf("after a name edit: %+v", u)
	}
}
