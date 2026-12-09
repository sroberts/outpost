package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/supervisor"
)

// fakeAllowExposure is fakeExposure that can set who opens an app too.
type fakeAllowExposure struct {
	*fakeExposure
	mu     sync.Mutex
	allow  []string
	resets []string
}

func (f *fakeAllowExposure) SetAllow(_ context.Context, service string, allow []string, by string) error {
	for _, a := range allow {
		if strings.Contains(a, " ") {
			return errors.New(`allow entry "` + a + `" isn't a username`)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.allow = append(f.allow, service+" ["+strings.Join(allow, ",")+"] by "+by)
	return nil
}

func (f *fakeAllowExposure) ResetAllow(_ context.Context, service, by string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resets = append(f.resets, service+" by "+by)
	return nil
}

func (f *fakeAllowExposure) log() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.allow...), append([]string(nil), f.resets...)
}

// allowHarness has wiki, which the portal let jo and the family group
// open over a manifest that let everyone; yarr, open to everyone; and notes,
// whose manifest names someone not here yet.
func allowHarness(t *testing.T) (*harness, *fakeAllowExposure) {
	t.Helper()
	h, f := exposureHarness(t)
	a := &fakeAllowExposure{fakeExposure: f}
	h.g.exposure = a
	h.withServices(
		supervisor.ServiceStatus{Name: "wiki", Status: "running", Allow: []string{"jo", "group:family"}, AllowFromPortal: true},
		supervisor.ServiceStatus{Name: "yarr", Status: "running"},
		supervisor.ServiceStatus{Name: "notes", Status: "running", Allow: []string{"newbie"}},
	)
	h.addUser(auth.User{Username: "jo", DisplayName: "Jo", Groups: []string{"family"}})
	h.addUser(auth.User{Username: "kim", DisplayName: "Kim"})
	return h, a
}

// accessPanel is the part of the catalog that is app's "Who can open it".
func accessPanel(t *testing.T, page, app string) string {
	t.Helper()
	i := strings.Index(page, `id="set-access-`+app+`"`)
	if i < 0 {
		t.Fatalf("no access panel for %s:\n%s", app, page)
	}
	rest := page[i:]
	return rest[:strings.Index(rest, "</details>")]
}

func TestAccess_ShowsWhoCanOpenEachApp(t *testing.T) {
	h, _ := allowHarness(t)
	page := body(t, h.get(h.signedIn("root"), portal+"/"))

	wiki := accessPanel(t, page, "wiki")
	for _, want := range []string{
		`<span class="count">Jo and the family group</span>`,
		`value="group:family" checked> The family group`,
		`value="jo" checked> Jo`,
		`value="kim"> Kim`,
		`value="some" checked`,
		"Set here, over the manifest, which lets everyone open it.",
		"Use the manifest's setting",
	} {
		if !strings.Contains(wiki, want) {
			t.Errorf("wiki's panel lacks %q:\n%s", want, wiki)
		}
	}
	// Admins aren't offered: they open every app anyway.
	if strings.Contains(wiki, `value="root"`) {
		t.Error("the admin is offered")
	}

	yarr := accessPanel(t, page, "yarr")
	if !strings.Contains(yarr, `<span class="count">everyone</span>`) || !strings.Contains(yarr, `value="everyone" checked`) {
		t.Errorf("yarr's panel:\n%s", yarr)
	}
	if strings.Contains(yarr, "Use the manifest") {
		t.Error("yarr, which the portal never set, offers to go back to the manifest")
	}

	// Someone the manifest names before they're added stays ticked, so
	// saving doesn't drop them.
	notes := accessPanel(t, page, "notes")
	if !strings.Contains(notes, `value="newbie" checked> newbie <span class="hint">(nobody here by that name yet)`) {
		t.Errorf("notes' panel:\n%s", notes)
	}

	// Only an admin's catalog has it.
	if page := body(t, h.get(h.signedIn("kim"), portal+"/")); strings.Contains(page, "set-access-") {
		t.Error("a non-admin's catalog has an access panel")
	}
}

func saveAccess(h *harness, c *http.Client, app, who string, allow ...string) *http.Response {
	h.t.Helper()
	return h.post(c, portal+"/settings", portal, url.Values{"action": {"access-save"}, "app": {app}, "who": {who}, "allow": allow})
}

func TestAccess_SaveSomeEveryoneAndReset(t *testing.T) {
	h, a := allowHarness(t)
	root := h.signedIn("root")
	rec := h.recording()

	resp := saveAccess(h, root, "yarr", "some", "kim", "group:family", "kim")
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "done=access-saved") {
		t.Fatalf("save = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	// Everyone, whatever's ticked: the ticks only count for "only these".
	_ = body(t, saveAccess(h, root, "wiki", "everyone", "jo"))
	resp = h.post(root, portal+"/settings", portal, url.Values{"action": {"access-reset"}, "app": {"wiki"}})
	_ = body(t, resp)
	if !strings.Contains(resp.Header.Get("Location"), "done=access-reset") {
		t.Errorf("reset went to %s", resp.Header.Get("Location"))
	}
	set, resets := a.log()
	if want := []string{"yarr [kim,group:family] by root", "wiki [] by root"}; strings.Join(set, "|") != strings.Join(want, "|") {
		t.Errorf("set %q; want %q", set, want)
	}
	if len(resets) != 1 || resets[0] != "wiki by root" {
		t.Errorf("resets %q", resets)
	}
	var msgs []string
	for _, e := range rec.wait(t, 3) {
		msgs = append(msgs, e.message)
	}
	words := strings.Join(msgs, "\n")
	for _, want := range []string{"root let only kim, group:family open yarr", "root let everyone open wiki", "root went back to the manifest's setting for who may open wiki"} {
		if !strings.Contains(words, want) {
			t.Errorf("the feed lacks %q:\n%s", want, words)
		}
	}

	// The notice says who can open it now. The fake doesn't change the
	// routes, so wiki is still Jo and the family group, and yarr everyone.
	page := body(t, h.get(root, portal+"/?app=wiki&done=access-saved"))
	if !strings.Contains(accessPanel(t, page, "wiki"), "Saved: only Jo and the family group can open Wiki, besides admins.") {
		t.Error("no confirmation in wiki's panel")
	}
	page = body(t, h.get(root, portal+"/?app=yarr&done=access-reset"))
	if !strings.Contains(accessPanel(t, page, "yarr"), "Back to the manifest: everyone who can sign in can open Yarr.") {
		t.Error("no confirmation in yarr's panel")
	}
}

// "Only these" with nobody ticked would be an empty list, which means
// everyone: it's refused rather than read that way.
func TestAccess_NobodyTickedIsRefused(t *testing.T) {
	h, a := allowHarness(t)
	resp := saveAccess(h, h.signedIn("root"), "yarr", "some")
	page := body(t, resp)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(accessPanel(t, page, "yarr"), "Tick at least one person or group, or choose everyone") {
		t.Errorf("nobody ticked = %d\n%s", resp.StatusCode, page)
	}
	// The panel shows what was sent, not the setting it was refused over.
	if p := accessPanel(t, page, "yarr"); !strings.Contains(p, `value="some" checked`) || strings.Contains(p, `value="everyone" checked`) {
		t.Errorf("the refused form isn't shown as sent:\n%s", p)
	}
	for _, who := range []string{"", "anyone"} {
		resp := saveAccess(h, h.signedIn("root"), "yarr", who, "kim")
		_ = body(t, resp)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("who=%q = %d", who, resp.StatusCode)
		}
	}
	// A refusal from the rules shows there too.
	resp = saveAccess(h, h.signedIn("root"), "yarr", "some", "not a name")
	if page := body(t, resp); resp.StatusCode != http.StatusBadRequest || !strings.Contains(page, "isn&#39;t a username") {
		t.Errorf("a bad entry = %d", resp.StatusCode)
	}
	if set, _ := a.log(); len(set) != 0 {
		t.Errorf("set %q", set)
	}
}

func TestAccess_AdminsOnlyAndSameOrigin(t *testing.T) {
	h, a := allowHarness(t)
	if resp := saveAccess(h, h.signedIn("kim"), "yarr", "some", "kim"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("non-admin = %d", resp.StatusCode)
	}
	resp := h.post(h.signedIn("root"), portal+"/settings", "https://evil.example", url.Values{"action": {"access-save"}, "app": {"yarr"}, "who": {"some"}, "allow": {"kim"}})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin = %d", resp.StatusCode)
	}
	if set, _ := a.log(); len(set) != 0 {
		t.Errorf("set %q", set)
	}
}

// The invite form offers the apps not open to everyone, and ticking one
// adds the new person to its list.
func TestAccess_InviteLetsThemOpenTickedApps(t *testing.T) {
	h, a := allowHarness(t)
	root := h.signedIn("root")
	page := body(t, h.get(root, portal+"/people"))
	form := page[strings.Index(page, `id="invite"`):]
	form = form[:strings.Index(form, "</form>")]
	if !strings.Contains(form, `name="app" value="wiki"`) || !strings.Contains(form, `name="app" value="notes"`) {
		t.Errorf("the invite form doesn't offer wiki and notes:\n%s", form)
	}
	if strings.Contains(form, `value="yarr"`) {
		t.Error("the invite form offers yarr, which everyone opens")
	}

	// yarr, open to everyone, is left as it is even if a form names it.
	resp := h.post(root, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Alex"}, "app": {"wiki", "yarr"}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "Alex can open Wiki, and every app open to everyone here.") {
		t.Fatalf("invite = %d\n%s", resp.StatusCode, page)
	}
	if set, _ := a.log(); len(set) != 1 || set[0] != "wiki [jo,group:family,alex] by root" {
		t.Errorf("set %q", set)
	}

	// An admin opens everything: nothing to add.
	_ = body(t, h.post(root, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Bo"}, "admin": {"1"}, "app": {"notes"}}))
	if set, _ := a.log(); len(set) != 1 {
		t.Errorf("an admin's invite changed an allow list: %q", set)
	}
}

// A person's page lists what they can open and why, said of them.
func TestPerson_ListsTheAppsTheyCanOpen(t *testing.T) {
	h, _ := allowHarness(t)
	root := h.signedIn("root")
	page := body(t, h.get(root, portal+"/people/jo"))
	for _, want := range []string{"Apps they can open", `/">Wiki</a> <span class="hint">Shared with them by name`, `/">Yarr</a> <span class="hint">Open to everyone here`} {
		if !strings.Contains(page, want) {
			t.Errorf("jo's page lacks %q", want)
		}
	}
	if strings.Contains(page, ">Notes</a>") {
		t.Error("jo's page lists notes, which only newbie may open")
	}
	if page := body(t, h.get(root, portal+"/people/kim")); strings.Contains(page, ">Wiki</a>") {
		t.Error("kim's page lists wiki")
	}
}

// Someone a ticked group already lets in is said to be, so leaving them
// unticked doesn't read as shutting them out; ticked, they need no note.
func TestAccess_SaysWhoAGroupAlreadyLetsIn(t *testing.T) {
	ps := people{
		users:  []auth.User{{Username: "jo", DisplayName: "Jo", Groups: []string{"family"}}, {Username: "kim", Groups: []string{"family"}}},
		groups: []string{"family"},
	}
	row := accessRowFor(route{Name: "wiki", Allow: []string{"group:family", "kim"}}, ps)
	notes := map[string]string{}
	for _, o := range row.Options {
		notes[o.Value] = o.Label + "|" + o.Note
	}
	if notes["jo"] != "Jo|already in through the family group" {
		t.Errorf("jo = %q", notes["jo"])
	}
	if notes["kim"] != "kim|" {
		t.Errorf("kim = %q", notes["kim"])
	}
	if notes["group:family"] != "The family group: Jo, kim|" {
		t.Errorf("family = %q", notes["group:family"])
	}
}

// A refused form's notes follow its ticks, not the setting it was refused
// over: with the family group unticked, Jo isn't "already in" through it.
func TestAccess_RefusedFormNotesFollowItsTicks(t *testing.T) {
	ps := people{users: []auth.User{{Username: "jo", DisplayName: "Jo", Groups: []string{"family"}}}, groups: []string{"family"}}
	row := accessRowFor(route{Name: "wiki", Allow: []string{"group:family"}}, ps)
	row.keep("some", nil)
	for _, o := range row.Options {
		if o.Value == "jo" && o.Note != "" {
			t.Errorf("jo's note on the refused form = %q", o.Note)
		}
	}
}

// An invite whose groups already open a ticked app adds no name to it: a
// name would outlast their leaving the group.
func TestAccess_InviteAddsNoNameAGroupCovers(t *testing.T) {
	h, a := allowHarness(t)
	resp := h.post(h.signedIn("root"), portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Max"}, "groups": {"family"}, "app": {"wiki"}})
	if page := body(t, resp); !strings.Contains(page, "Max can open Wiki") {
		t.Errorf("invite:\n%s", page)
	}
	if set, _ := a.log(); len(set) != 0 {
		t.Errorf("set %q; the family group already lets them in", set)
	}
}

// The groups fields offer the groups people are in, since a mistyped group
// is a new one that opens nothing; and each access panel names its app.
func TestAccess_GroupsAreOfferedAndPanelsNamed(t *testing.T) {
	h, _ := allowHarness(t)
	root := h.signedIn("root")
	for _, path := range []string{"/people", "/people/kim"} {
		page := body(t, h.get(root, portal+path))
		if !strings.Contains(page, `list="known-groups"`) || !strings.Contains(page, `<datalist id="known-groups"><option value="family"></option></datalist>`) {
			t.Errorf("%s offers no groups", path)
		}
	}
	if !strings.Contains(accessPanel(t, body(t, h.get(root, portal+"/")), "wiki"), `<span class="set-name">Who can open Wiki</span>`) {
		t.Error("wiki's panel doesn't name it")
	}
}
