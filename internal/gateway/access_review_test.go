package gateway

import (
	"net/url"
	"strings"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/supervisor"
)

// An invite adds the new person to the allow list in force now, not the
// one the route table last saw, which written back whole would drop
// whoever was let in since.
func TestAccess_InviteAddsToTheListInForceNow(t *testing.T) {
	h, a := allowHarness(t)
	root := h.signedIn("root")
	fs := h.g.services.(*fakeServices)
	fs.mu.Lock()
	for i := range fs.list {
		if fs.list[i].Name == "wiki" {
			fs.list[i].Allow = []string{"jo", "group:family", "kim"}
		}
	}
	fs.mu.Unlock()

	_ = body(t, h.post(root, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Alex"}, "app": {"wiki"}}))
	if set, _ := a.log(); len(set) != 1 || set[0] != "wiki [jo,group:family,kim,alex] by root" {
		t.Errorf("set %q, want kim kept", set)
	}
}

// Two apps of one title are told apart in the invite form by name.
func TestAccess_InviteFormTellsSameTitledAppsApart(t *testing.T) {
	h, _ := allowHarness(t)
	h.withServices(
		supervisor.ServiceStatus{Name: "wiki", Status: "running", Title: "Notes", Allow: []string{"jo"}},
		supervisor.ServiceStatus{Name: "notes", Status: "running", Allow: []string{"newbie"}},
	)
	root := h.signedIn("root")
	page := body(t, h.get(root, portal+"/people"))
	form := page[strings.Index(page, `id="invite"`):]
	form = form[:strings.Index(form, "</form>")]
	for _, want := range []string{`value="wiki"> Notes (wiki)`, `value="notes"> Notes (notes)`} {
		if !strings.Contains(form, want) {
			t.Errorf("the invite form lacks %q:\n%s", want, form)
		}
	}
}

// An admin is let in by neither name nor group, and the reason says so
// rather than naming a group of no name.
func TestWhyAllowed_AnAdminNamesNoEmptyGroup(t *testing.T) {
	why := whyAllowed(auth.User{Username: "root", Admin: true}, route{Name: "wiki", Allow: []string{"kim"}}, false)
	if strings.Contains(why, "the  group") || why == "" {
		t.Errorf("why = %q", why)
	}
}
