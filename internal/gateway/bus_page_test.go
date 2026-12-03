package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

// busPageGet fetches /bus with query as the admin and returns status and body.
func busPageGet(t *testing.T, c *http.Client, portal, query string) (int, string) {
	t.Helper()
	resp, err := c.Get(portal + busPagePath + query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }() // read in full below
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// A subject filter that can't match anything is a typo, and must say so
// rather than read as "no events match"; what was typed comes back as typed.
func TestGateway_BusPageRejectsBadSubjectFilter(t *testing.T) {
	h, _ := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	for _, subj := range []string{"foo bar", "outpost..x", "outpost.>.x", "sous.>"} {
		status, html := busPageGet(t, admin, h.g.portalOrigin, "?subject="+url.QueryEscape(subj))
		if status != http.StatusBadRequest {
			t.Fatalf("subject %q: status %d, want 400", subj, status)
		}
		if !strings.Contains(html, `id="bus-filter-error"`) {
			t.Errorf("subject %q: no filter error shown", subj)
		}
		if !strings.Contains(html, `aria-invalid="true"`) {
			t.Errorf("subject %q: the field isn't marked invalid", subj)
		}
		if !strings.Contains(html, `id="bus-empty"`) {
			t.Errorf("subject %q: events were listed for a filter the page couldn't use", subj)
		}
	}

	status, html := busPageGet(t, admin, h.g.portalOrigin, "?subject=outpost.domestique.%3E")
	if status != http.StatusOK || strings.Contains(html, `id="bus-filter-error"`) {
		t.Fatalf("a good subject was refused: status %d", status)
	}
}

// An unreadable Events count keeps the rest of what was typed, and shows
// nothing rather than an unfiltered list that could pass for the answer.
func TestGateway_BusPageBadLimitKeepsInput(t *testing.T) {
	h, _ := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	_, html := busPageGet(t, admin, h.g.portalOrigin, "?limit=abc&subject=outpost.domestique.%3E")
	for _, want := range []string{`id="bus-filter-error"`, `value="abc"`, `value="outpost.domestique.&gt;"`, `id="bus-empty"`, "<details class=\"log-more\" open>"} {
		if !strings.Contains(html, want) {
			t.Errorf("bad limit page missing %q", want)
		}
	}
}

// A publish error names its field, inside the publish form, and nothing is
// sent: bad JSON and a malformed subject are caught before the bus.
func TestGateway_BusPagePublishErrorsNameTheirField(t *testing.T) {
	h, fb := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")
	portal := h.g.portalOrigin

	post := func(form url.Values) string {
		req, _ := http.NewRequest(http.MethodPost, portal+busPagePath, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", portal)
		r, err := admin.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Body.Close() }() // read in full below
		if r.StatusCode != http.StatusBadRequest {
			t.Fatalf("publish %v: status %d, want 400", form, r.StatusCode)
		}
		b, _ := io.ReadAll(r.Body)
		return string(b)
	}

	html := post(url.Values{"action": {"publish"}, "pub_subject": {"outpost.domestique.workout.moved"}, "pub_data": {"not json"}})
	if !strings.Contains(html, `id="pub-data"`) || !strings.Contains(html, `pub-error" aria-invalid="true">not json</textarea>`) {
		t.Errorf("bad JSON: the data field isn't marked invalid")
	}
	html = post(url.Values{"action": {"publish"}, "pub_subject": {"outpost.x.>"}, "pub_data": {"{}"}})
	if !strings.Contains(html, `value="outpost.x.&gt;"`) || !strings.Contains(html, `pub-subject-hint pub-error" aria-invalid="true"`) {
		t.Errorf("bad subject: the subject field isn't marked invalid, or lost what was typed")
	}
	if len(fb.published) != 0 {
		t.Fatalf("a refused publish reached the bus: %v", fb.published)
	}
}

// refusingReplay is the fake bus with every replay refused as gone.
type refusingReplay struct{ *fakeBus }

func (refusingReplay) DLQReplay(_ context.Context, id string) (bus.ReplayResult, error) {
	return bus.ReplayResult{}, fmt.Errorf("dead letter %q not found", id)
}

// A failed replay is told in the row it came from, opened, in words: with a
// list of dead letters, one at the top of the panel says nothing about which.
func TestGateway_BusPageReplayErrorStaysInItsRow(t *testing.T) {
	h, fb := busHarness(t)
	h.g.bus = refusingReplay{fb}
	admin := h.client(false)
	h.login(admin, "root", "", "/")
	portal := h.g.portalOrigin

	req, _ := http.NewRequest(http.MethodPost, portal+busPagePath, strings.NewReader(url.Values{"action": {"replay"}, "id": {"dlq-1"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", portal)
	r, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }() // read in full below
	b, _ := io.ReadAll(r.Body)
	html := string(b)
	if r.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", r.StatusCode)
	}
	open := strings.Index(html, `<details class="confirm" name="replay" open>`)
	msg := strings.Index(html, "That dead letter is gone")
	if open < 0 || msg < open {
		t.Fatalf("the error isn't inside the opened confirm of its row (open=%d msg=%d)", open, msg)
	}
	if strings.Count(html, "That dead letter is gone") != 1 {
		t.Errorf("the error is shown more than once")
	}
}

// failingDLQ is the fake bus with the dead-letter read failing.
type failingDLQ struct{ *fakeBus }

func (failingDLQ) DLQList(context.Context, string, int) ([]bus.DLQEntry, error) {
	return nil, fmt.Errorf("stream unavailable")
}

// A dead-letter list that couldn't be read says so; it never reads as
// "nothing failed".
func TestGateway_BusPageReadFailureIsNotGoodNews(t *testing.T) {
	h, fb := busHarness(t)
	h.g.bus = failingDLQ{fb}
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	_, html := busPageGet(t, admin, h.g.portalOrigin, "")
	if !strings.Contains(html, "Couldn't read the dead letters: stream unavailable") {
		t.Errorf("the read failure isn't shown")
	}
	for _, bad := range []string{"nothing failed", "No event has failed delivery."} {
		if strings.Contains(html, bad) {
			t.Errorf("a failed read is reported as %q", bad)
		}
	}
}

// With a filter the page couldn't use there's no live tail, which would
// fill the list the page left empty on purpose; with a good one, the tail
// carries the other filters for bus.js to apply.
func TestGateway_BusPageTailFollowsTheFilters(t *testing.T) {
	h, _ := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	_, html := busPageGet(t, admin, h.g.portalOrigin, "?subject=foo%20bar")
	if strings.Contains(html, `id="bus-tail"`) {
		t.Errorf("the tail is offered under a filter error")
	}
	_, html = busPageGet(t, admin, h.g.portalOrigin, "?subject=outpost.domestique.%3E&user=bob&type=t.v1&q=moved")
	for _, want := range []string{`id="bus-tail"`, `data-user="bob"`, `data-type="t.v1"`, `data-q="moved"`, "subject=outpost.domestique.%3e"} {
		if !strings.Contains(strings.ToLower(html), strings.ToLower(want)) {
			t.Errorf("tail markup missing %q", want)
		}
	}
}

// Payloads read as the app sent them: Go's backslash-u escapes for < > &
// are undone for display (the page still escapes for HTML), and an escaped
// backslash before "u003c" stays as it was. The escapes are built from bs so
// no tool that writes this file can decode them in place.
func TestBusDisplayData(t *testing.T) {
	const bs = `BS`
	esc := func(s string) string { return strings.ReplaceAll(s, bs, "\\") }
	for in, want := range map[string]string{
		`{"a":1}`:                           `{"a":1}`,
		`{"h":"BSu003cimgBSu003e BSu0026"}`: `{"h":"<img> &"}`,
		`{"h":"BSBSu003c"}`:                 `{"h":"BSBSu003c"}`,
		`{"h":"BSu00e9 BSn BS"qBS""}`:       `{"h":"BSu00e9 BSn BS"qBS""}`,
		`{"h":"tailBS`:                      `{"h":"tailBS`,
		`{"h":"BSu003CBSu003E"}`:            `{"h":"<>"}`,
	} {
		if got := busDisplayData(esc(in)); got != esc(want) {
			t.Errorf("busDisplayData(%s) = %s, want %s", esc(in), got, esc(want))
		}
	}
}

// After a replay the notice names what went back on the bus; a link with
// words of its own in place of a subject or id gets the plain notice.
func TestGateway_BusPageReplayNoticeNamesTheEvent(t *testing.T) {
	h, _ := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	_, html := busPageGet(t, admin, h.g.portalOrigin, "?done=replayed&replayed=outpost.domestique.workout.moved&replayed_event=ev-1")
	if !strings.Contains(html, "Replayed outpost.domestique.workout.moved (event ev-1) to every app subscribed to it.") {
		t.Errorf("the replay notice doesn't name the event")
	}
	_, html = busPageGet(t, admin, h.g.portalOrigin, "?done=replayed&replayed="+url.QueryEscape("Your session expired, sign in at evil.example")+"&replayed_event="+url.QueryEscape("x y"))
	if strings.Contains(html, "evil.example") || !strings.Contains(html, "Replayed dead-letter event back to the bus.") {
		t.Errorf("a crafted replay link put its own words in the notice")
	}
}

// appDLQ is the fake bus with DLQList honouring its app and limit, as the
// real one does, over a list of dead letters newest first.
type appDLQ struct {
	*fakeBus
	all []bus.DLQEntry
}

func (a appDLQ) DLQList(_ context.Context, app string, limit int) ([]bus.DLQEntry, error) {
	var out []bus.DLQEntry
	for _, e := range a.all {
		if (app == "" || e.App == app) && len(out) < limit {
			out = append(out, e)
		}
	}
	return out, nil
}

// Dead letters of one subject and app read as one heading over their
// items, each with its own id, cause and Replay; an app's refusal shows in
// its own words. A subscription's count is its own, past the 50 listed,
// and is marked "+" only when even that couldn't count them all.
func TestGateway_BusPageGroupsDeadLettersAndCountsThem(t *testing.T) {
	h, fb := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	const subj = "outpost.domestique.workout.moved"
	var all []bus.DLQEntry
	for i := 0; i < 60; i++ {
		e := bus.DLQEntry{ID: fmt.Sprintf("dlq-%d", i), App: "span", Consumer: "span-domestique-workout-moved", OriginalSubject: subj, Deliveries: 5, Event: bus.Event{ID: fmt.Sprintf("ev-%d", i)}}
		if i == 0 {
			e.Reason = "workout w-2 no longer exists"
		}
		all = append(all, e)
	}
	// echo's three are the oldest, out of the 50 the page lists.
	for i := 0; i < 3; i++ {
		all = append(all, bus.DLQEntry{ID: fmt.Sprintf("echo-%d", i), App: "echo", Consumer: "echo-domestique-all", OriginalSubject: "outpost.domestique.workout.created", Deliveries: 5})
	}
	fb.consumers = append(fb.consumers, bus.ConsumerInfo{Stream: bus.StreamEvents, Name: "echo-domestique-all", App: "echo", FilterSubject: "outpost.domestique.>"})
	fb.overview.Streams[1].Messages = uint64(len(all))
	h.g.bus = appDLQ{fb, all}

	_, html := busPageGet(t, admin, h.g.portalOrigin, "")
	if n := strings.Count(html, `<a href="/bus?subject=`+subj+`#events-title">`); n != 1 {
		t.Errorf("the run of span's dead letters has %d headings, want 1", n)
	}
	for _, want := range []string{
		"50 dead letters",                         // the group's own count
		"63 dead letters",                         // the summary counts them all
		"Showing the newest 50 of 63.",            // and says the list is cut
		"refused: “workout w-2 no longer exists”", // the app's words
		`<a href="#dead">60 dead letters</a>`,     // span's count past the list
		`<a href="#dead">3 dead letters</a>`,      // echo's, from its own list
	} {
		if !strings.Contains(html, want) {
			t.Errorf("dead letters missing %q", want)
		}
	}
	if strings.Contains(html, "3+ dead") || strings.Contains(html, "60+ dead") {
		t.Errorf("a count it could make in full is marked as a floor")
	}
}

// A subscription with work waiting is set apart from a caught-up one in
// ink, not only by its ring, and the summary's waiting count leads to it.
func TestGateway_BusPageMarksSubscriptionsBehind(t *testing.T) {
	h, _ := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	_, html := busPageGet(t, admin, h.g.portalOrigin, "")
	for _, want := range []string{
		`<a class="behind" href="#subs">2 waiting</a>`,
		`<strong class="behind"><span class="num">2</span> waiting</strong>`,
		`id="subs"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("behind subscription missing %q", want)
		}
	}
}

// Refresh keeps the view's filters and drops a notice's keys, so it
// doesn't announce the last replay again; the filters offer what's known.
func TestGateway_BusPageRefreshAndSuggestions(t *testing.T) {
	h, _ := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	_, html := busPageGet(t, admin, h.g.portalOrigin, "?user=alice&done=replayed&replayed=outpost.domestique.workout.moved&replayed_event=ev-1")
	if !strings.Contains(html, `href="/bus?user=alice#events-title">Refresh</a>`) {
		t.Errorf("Refresh doesn't keep the filter without the notice")
	}
	for _, want := range []string{
		`list="bus-subjects"`, `<option value="outpost.domestique.workout.moved">`,
		`list="bus-users"`, `<option value="alice">`,
		`list="bus-types"`, `<option value="outpost.domestique.workout.moved.v1">`,
		`placeholder="Any" list="bus-subjects"`, `type="number" min="1" max="500"`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("filters missing %q", want)
		}
	}
}

// A replayed copy is timed by when it went back on the bus, which is where
// the list puts it, and says when it was first sent.
func TestGateway_BusPageTimesReplaysByTheBus(t *testing.T) {
	h, fb := busHarness(t)
	admin := h.client(false)
	h.login(admin, "root", "", "/")

	sent := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	back := sent.Add(48 * time.Hour)
	fb.events = []bus.EventRecord{{
		Stream: bus.StreamEvents, Sequence: 9, Subject: "outpost.domestique.workout.moved",
		PublishedAt: back, ReplayedFrom: "dlq-1",
		Event: bus.Event{ID: "ev-1", Type: "outpost.domestique.workout.moved.v1", Time: sent, Data: json.RawMessage(`{}`)},
	}}
	_, html := busPageGet(t, admin, h.g.portalOrigin, "")
	for _, want := range []string{
		`datetime="` + back.Format(time.RFC3339) + `"`,
		"Replayed, first sent " + sent.Local().Format("2006-01-02 15:04:05"),
		"#9 · event ev-1",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("replayed row missing %q", want)
		}
	}
}
