package gateway

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/sroberts/outpost/internal/auth"
)

// What the form sends is marked as asked for, so the mail service counts it
// against the form's own smaller limit (mail.AskedLimit); what an admin
// sends isn't, so the form can never use up the admins' share.
func TestForgot_MailIsCountedApartFromAdmins(t *testing.T) {
	h, sm := mailedHarness(t)
	_ = body(t, askForgot(h, h.client(false), "alice"))
	h.g.forgot.sending.Wait()
	root := h.signedIn("root")
	_ = body(t, h.post(root, portal+"/people", portal, url.Values{"action": {"invite"}, "display_name": {"Alex"}, "email": {"alex@example.com"}, "send": {"1"}}))
	got := sm.sent()
	if len(got) != 2 {
		t.Fatalf("sent %d; want 2", len(got))
	}
	if !got[0].Asked {
		t.Error("the form's message isn't marked as asked for")
	}
	if got[1].Asked {
		t.Error("an admin's invite is marked as asked for")
	}
}

// A burst sent together can't all get past the throttle before the first of
// them is counted.
func TestForgot_ParallelRequestsAreThrottled(t *testing.T) {
	h, _ := mailedHarness(t)
	c := h.client(false)
	const n = 40
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		codes = map[int]int{}
		start = make(chan struct{})
	)
	form := url.Values{"name": {"nobody"}}.Encode()
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequest(http.MethodPost, portal+"/forgot", strings.NewReader(form))
			if err != nil {
				t.Error(err)
				return
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Origin", portal)
			<-start
			resp, err := c.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			_ = resp.Body.Close()
			mu.Lock()
			codes[resp.StatusCode]++
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()
	h.g.forgot.sending.Wait()
	// The same as one after another: the free allowance, and the one whose
	// failure starts the backing off.
	if passed := codes[http.StatusSeeOther]; passed > forgotFree+1 {
		t.Errorf("%d of %d parallel requests got through; want at most %d (%v)", passed, n, forgotFree+1, codes)
	}
	if codes[http.StatusSeeOther]+codes[http.StatusTooManyRequests] != n {
		t.Errorf("unexpected answers: %v", codes)
	}
}

// A reset link an admin made isn't replaced by the form, which anyone can
// use for anyone; and the answer is the same as ever.
func TestForgot_LeavesAnAdminsLinkAlone(t *testing.T) {
	h, sm := mailedHarness(t)
	root := h.signedIn("root")
	page := body(t, h.post(root, portal+"/people", portal, url.Values{"action": {"reset"}, "username": {"alice"}}))
	link := shownLink(t, page)

	resp := askForgot(h, h.client(false), "alice")
	_ = body(t, resp)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/forgot?sent=1" {
		t.Errorf("forgot = %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	h.g.forgot.sending.Wait()
	if got := sm.sent(); len(got) != 0 {
		t.Errorf("the form sent a link over an admin's: %+v", got)
	}
	if page := body(t, h.get(h.client(true), link)); !strings.Contains(page, "Choose a new password") {
		t.Errorf("the admin's link stopped working:\n%s", page)
	}
}

// A link goes only to an email an admin set or confirmed: one someone typed
// themselves may not be theirs.
func TestForgot_NothingToASelfSetEmail(t *testing.T) {
	h, sm := mailedHarness(t)
	if err := h.store.SetOwnProfile("alice", "Alice Liddell", "alice@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "alice@elsewhere.example"} {
		resp := askForgot(h, h.client(false), name)
		_ = body(t, resp)
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/forgot?sent=1" {
			t.Errorf("%s: %d %s", name, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	h.g.forgot.sending.Wait()
	if got := sm.sent(); len(got) != 0 {
		t.Fatalf("a link went to a self-set email: %+v", got)
	}

	// Once an admin saves it, it counts.
	if err := h.store.SetProfile("alice", "Alice Liddell", "alice@elsewhere.example"); err != nil {
		t.Fatal(err)
	}
	_ = body(t, askForgot(h, h.client(false), "alice"))
	h.g.forgot.sending.Wait()
	if got := sm.sent(); len(got) != 1 || got[0].To != "alice@elsewhere.example" {
		t.Errorf("after an admin confirmed it, sent %+v", got)
	}
}

// Who the form names is looked up after the answer, not before it, so how
// long the answer takes can't say whether they're here: with the lookup
// held, the answer still comes, and it's the one every request gets.
func TestForgot_AnswersBeforeLookingAnyoneUp(t *testing.T) {
	h, sm := mailedHarness(t)
	release := make(chan struct{})
	var looked sync.WaitGroup
	h.g.forgot.lookup = func(name string) (auth.User, bool) {
		defer looked.Done()
		<-release
		return h.g.forgotten(name)
	}
	looked.Add(2)
	for _, name := range []string{"alice", "nobody"} {
		resp := askForgot(h, h.client(false), name)
		_ = body(t, resp)
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/forgot?sent=1" {
			t.Errorf("%s: %d %s", name, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	if got := sm.sent(); len(got) != 0 {
		t.Errorf("sent before anyone was looked up: %+v", got)
	}
	close(release)
	looked.Wait()
	h.g.forgot.sending.Wait()
	if got := sm.sent(); len(got) != 1 || got[0].To != "alice@example.com" {
		t.Errorf("sent %+v; want one, to alice", got)
	}
}
