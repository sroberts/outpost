package gateway

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/mail"
)

// sentMail is the mail service with Outpost's own messages kept here
// rather than sent to Gmail.
type sentMail struct {
	Mail
	mu  sync.Mutex
	got []mail.System
	err error
}

func (m *sentMail) SendSystem(_ context.Context, s mail.System) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.got = append(m.got, s)
	return nil
}

func (m *sentMail) sent() []mail.System {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]mail.System(nil), m.got...)
}

// mailedHarness is a portal whose mail has an account to send from, with
// root an admin and alice someone with a password and an email.
func mailedHarness(t *testing.T) (*harness, *sentMail) {
	t.Helper()
	h, svc, _ := mailHarness(t)
	if err := svc.SetAccount("outpost.home@gmail.com", "abcd efgh ijkl mnop", "root"); err != nil {
		t.Fatal(err)
	}
	if err := h.store.SetProfile("alice", "Alice Liddell", "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	sm := &sentMail{Mail: testedMail{svc}}
	h.g.mail = sm
	return h, sm
}

var issuedURL = regexp.MustCompile(`id="issued-url" class="copyable" type="text" value="([^"]+)"`)

// The link shown on the page, unescaped.
func shownLink(t *testing.T, page string) string {
	t.Helper()
	m := issuedURL.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no link on the page:\n%s", page)
	}
	return strings.ReplaceAll(m[1], "&amp;", "&")
}

func TestPeople_InviteCanBeEmailed(t *testing.T) {
	h, sm := mailedHarness(t)
	root := h.signedIn("root")

	page := body(t, h.get(root, portal+"/people"))
	if !strings.Contains(page, "Email the invite to them") {
		t.Fatal("the invite form doesn't offer to email it")
	}

	resp := h.post(root, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Alex Smith"}, "email": {"alex@example.com"}, "send": {"1"}})
	page = body(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "Emailed to alex@example.com") {
		t.Fatalf("invite = %d\n%s", resp.StatusCode, page)
	}
	got := sm.sent()
	if len(got) != 1 {
		t.Fatalf("sent %d messages; want 1", len(got))
	}
	m := got[0]
	if m.To != "alex@example.com" || !strings.HasPrefix(m.Subject, "You're invited to ") {
		t.Errorf("to %q, subject %q", m.To, m.Subject)
	}
	link := shownLink(t, page)
	for _, want := range []string{"Hi Alex,", "root has set you up", link, "Your username is alex.smith"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("the message lacks %q:\n%s", want, m.Text)
		}
	}
	// It's the link they'd have been sent by hand, which still shows.
	if !strings.Contains(link, "/welcome?t=") {
		t.Errorf("link %q", link)
	}

	// Unticked, nothing is sent.
	resp = h.post(root, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Bea"}, "email": {"bea@example.com"}})
	_ = body(t, resp)
	if n := len(sm.sent()); n != 1 {
		t.Errorf("an unticked invite was emailed: %d sent", n)
	}
}

func TestPeople_ResetCanBeEmailed(t *testing.T) {
	h, sm := mailedHarness(t)
	root := h.signedIn("root")
	page := body(t, h.get(root, portal+"/people"))
	if !strings.Contains(page, "Email it to alice@example.com") {
		t.Fatal("alice's reset form doesn't offer to email it")
	}
	resp := h.post(root, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"alice"}, "send": {"1"}})
	page = body(t, resp)
	if !strings.Contains(page, "Emailed to alice@example.com") {
		t.Fatalf("reset = %d\n%s", resp.StatusCode, page)
	}
	got := sm.sent()
	if len(got) != 1 || got[0].To != "alice@example.com" || !strings.Contains(got[0].Text, shownLink(t, page)) {
		t.Fatalf("sent %+v", got)
	}
	if !strings.Contains(got[0].Text, "/reset?t=") || !strings.Contains(got[0].Text, "keeps working until you use it") {
		t.Errorf("reset message:\n%s", got[0].Text)
	}
}

// A link that couldn't be emailed is still shown: it's made, and this is
// the one time it can be.
func TestPeople_EmailThatFailsStillShowsTheLink(t *testing.T) {
	h, sm := mailedHarness(t)
	sm.err = errors.New("gmail didn't take it: 535 bad credentials")
	root := h.signedIn("root")
	resp := h.post(root, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"alice"}, "send": {"1"}})
	page := body(t, resp)
	if !strings.Contains(page, "It couldn't be emailed: gmail didn&#39;t take it") {
		t.Errorf("no word of the failure:\n%s", page)
	}
	_ = shownLink(t, page)
	if strings.Contains(page, "Emailed to") {
		t.Error("the page says it was emailed")
	}
}

// Without mail, nothing offers to email a link.
func TestPeople_NoMailNoOffer(t *testing.T) {
	h, _, _ := personSetup(t)
	if err := h.store.SetProfile("jo", "Jo", "jo@example.com"); err != nil {
		t.Fatal(err)
	}
	page := body(t, h.get(h.signedIn("root"), portal+"/people"))
	if strings.Contains(page, `name="send"`) {
		t.Error("the page offers to email a link with no mail set up")
	}
}

func TestForgot_LoginLinksToIt(t *testing.T) {
	h := newHarness(t)
	if page := body(t, h.get(h.client(false), portal+"/login")); !strings.Contains(page, `href="/forgot"`) {
		t.Error("the sign-in page has no forgot-password link")
	}
}

// Without mail, the page says who can make a link, by the names they go by.
func TestForgot_WithoutMailNamesTheAdmins(t *testing.T) {
	h := newHarness(t)
	h.addUser(auth.User{Username: "scott", DisplayName: "Scott", Admin: true})
	h.addUser(auth.User{Username: "kim", DisplayName: "Kim", Admin: true})
	h.addUser(auth.User{Username: "jo", DisplayName: "Jo"})
	page := body(t, h.get(h.client(false), portal+"/forgot"))
	if !strings.Contains(page, "Ask Kim or Scott to make you a link") && !strings.Contains(page, "Ask Scott or Kim to make you a link") {
		t.Errorf("the page doesn't name the admins:\n%s", page)
	}
	if strings.Contains(page, `name="name"`) {
		t.Error("the page offers a form that can't send anything")
	}
}

func askForgot(h *harness, c *http.Client, name string) *http.Response {
	h.t.Helper()
	return h.post(c, portal+"/forgot", portal, url.Values{"name": {name}})
}

func TestForgot_EmailsAWorkingLink(t *testing.T) {
	h, sm := mailedHarness(t)
	c := h.client(false)
	resp := askForgot(h, c, "Alice")
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/forgot?sent=1" {
		t.Fatalf("forgot = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	h.g.forgot.sending.Wait()
	got := sm.sent()
	if len(got) != 1 || got[0].To != "alice@example.com" {
		t.Fatalf("sent %+v", got)
	}
	if got[0].ReplyTo != "" {
		t.Errorf("reply-to %q: nobody asked for this but them", got[0].ReplyTo)
	}
	for _, want := range []string{"Hi Alice,", "Someone asked to reset the password for alice", "If it wasn't you, ignore this email"} {
		if !strings.Contains(got[0].Text, want) {
			t.Errorf("the message lacks %q:\n%s", want, got[0].Text)
		}
	}
	link := regexp.MustCompile(`https?://\S+/reset\?t=\S+`).FindString(got[0].Text)
	if link == "" {
		t.Fatalf("no link in:\n%s", got[0].Text)
	}
	if page := body(t, h.get(h.client(true), link)); !strings.Contains(page, "Choose a new password") {
		t.Errorf("the emailed link doesn't open the reset page:\n%s", page)
	}
	if page := body(t, h.get(c, portal+"/forgot?sent=1")); !strings.Contains(page, "If that matches someone here with an email address") {
		t.Errorf("the answer:\n%s", page)
	}
}

func TestForgot_FindsThemByEmail(t *testing.T) {
	h, sm := mailedHarness(t)
	_ = body(t, askForgot(h, h.client(false), " ALICE@Example.com "))
	h.g.forgot.sending.Wait()
	if got := sm.sent(); len(got) != 1 || got[0].To != "alice@example.com" {
		t.Fatalf("sent %+v", got)
	}
}

// Whoever it names, the answer is the same, so the form can't be used to
// find out who's here; and only someone with a password and an email, who
// isn't turned off, is sent anything.
func TestForgot_AnswersTheSameAndSendsOnlyWhereItShould(t *testing.T) {
	h, sm := mailedHarness(t)
	h.addUser(auth.User{Username: "off", Email: "off@example.com"})
	if err := h.store.SetDisabled("off", true); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := InvitePerson(h.store, Invite{Username: "newbie", Email: "newbie@example.com"}, "root"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"nobody", "nobody@example.com", "root", "off", "newbie"} {
		resp := askForgot(h, h.client(false), name)
		_ = body(t, resp)
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/forgot?sent=1" {
			t.Errorf("%s: %d %s", name, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	h.g.forgot.sending.Wait()
	if got := sm.sent(); len(got) != 0 {
		t.Errorf("sent %+v", got)
	}
}

// One link per person per quarter hour, however often they're named.
func TestForgot_OneLinkPerPersonPerGap(t *testing.T) {
	h, sm := mailedHarness(t)
	_ = body(t, askForgot(h, h.client(false), "alice"))
	_ = body(t, askForgot(h, h.client(false), "alice@example.com"))
	h.g.forgot.sending.Wait()
	if n := len(sm.sent()); n != 1 {
		t.Fatalf("sent %d; want 1", n)
	}
	later := time.Now().Add(forgotGap)
	h.g.now = func() time.Time { return later }
	_ = body(t, askForgot(h, h.client(false), "alice"))
	h.g.forgot.sending.Wait()
	if n := len(sm.sent()); n != 2 {
		t.Errorf("after the gap, sent %d; want 2", n)
	}
}

func TestForgot_SlowsAnAddressThatKeepsAsking(t *testing.T) {
	h, _ := mailedHarness(t)
	c := h.client(false)
	var last int
	for range forgotFree + 2 {
		resp := askForgot(h, c, "nobody")
		_ = body(t, resp)
		last = resp.StatusCode
	}
	if last != http.StatusTooManyRequests {
		t.Errorf("request %d = %d; want 429", forgotFree+2, last)
	}
}

func TestForgot_RefusedCrossOrigin(t *testing.T) {
	h, sm := mailedHarness(t)
	resp := h.post(h.client(false), portal+"/forgot", "https://evil.example", url.Values{"name": {"alice"}})
	_ = body(t, resp)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin = %d", resp.StatusCode)
	}
	h.g.forgot.sending.Wait()
	if n := len(sm.sent()); n != 0 {
		t.Errorf("sent %d", n)
	}
}
