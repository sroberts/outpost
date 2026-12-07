package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/auth"
	"github.com/sroberts/outpost/internal/bus"
)

// Bus is the embedded event bus interface the gateway's API, MCP tools, and
// /bus admin page use. *bus.Service satisfies it.
type Bus interface {
	Overview(ctx context.Context) (bus.Overview, error)
	Events(ctx context.Context, q bus.EventQuery) ([]bus.EventRecord, error)
	Tail(ctx context.Context, subject string, fn func(bus.EventRecord) error) error
	Consumers(ctx context.Context, stream string) ([]bus.ConsumerInfo, error)
	DLQList(ctx context.Context, app string, limit int) ([]bus.DLQEntry, error)
	DLQReplay(ctx context.Context, id string) (bus.ReplayResult, error)
	Publish(ctx context.Context, req bus.PublishRequest) (bus.PublishResult, error)
}

const (
	busAPIPrefix      = "/.outpost/api/bus/"
	busAPIStreamsPath = "/.outpost/api/bus/streams"
	busAPIEventsPath  = "/.outpost/api/bus/events"
	busAPITailPath    = "/.outpost/api/bus/tail"
	busAPIConsumers   = "/.outpost/api/bus/consumers"
	busAPIDLQPath     = "/.outpost/api/bus/dlq"
	busAPIDLQReplay   = "/.outpost/api/bus/dlq/replay"
	busAPIPublishPath = "/.outpost/api/bus/publish"
	busJSPath         = "/.outpost/static/bus.js"
	busPagePath       = "/bus"
	busMaxAPIBody     = 1 << 20
	busTailHeartbeat  = 15 * time.Second
	busMaxTailLimit   = 500
	busMaxTailTimeout = 30 * time.Second
)

func isBusAPIPath(p string) bool {
	return strings.HasPrefix(p, busAPIPrefix)
}

// serveBusAPI handles /.outpost/api/bus/* for admin scripts and the /bus page's
// live EventSource tail. GET endpoints allow an admin session cookie or an
// unscoped admin access token; POST endpoints require an unscoped admin access
// token (no cookie) to eliminate cross-site POST risk.
func (g *Gateway) serveBusAPI(rw http.ResponseWriter, r *http.Request) {
	if g.bus == nil {
		removeAccessTokens(r.Header)
		http.Error(rw, "not found", http.StatusNotFound)
		return
	}
	if r.URL.Path == busAPITailPath {
		g.serveBusTailAPI(rw, r)
		return
	}

	w := &jsonErrors{ResponseWriter: rw}
	apiHeaders(w.Header())

	allowCookies := r.Method == http.MethodGet
	a, ok := g.logsCaller(w, r, "bus API", allowCookies)
	if !ok {
		return
	}
	if a.scope != nil {
		http.Error(w, "an unscoped admin token is required for the event bus API", http.StatusForbidden)
		return
	}
	a.passed()

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	switch r.URL.Path {
	case busAPIStreamsPath:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		ov, err := g.bus.Overview(ctx)
		if err != nil {
			g.lg("err", err).Errorf("gateway: bus streams: %v", err)
			http.Error(w, "couldn't read bus streams", http.StatusInternalServerError)
			return
		}
		writeBusJSON(w, http.StatusOK, ov)

	case busAPIEventsPath:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q, err := parseBusEventQuery(r.URL.Query())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		evs, err := g.bus.Events(ctx, q)
		var partial *bus.PartialError
		if err != nil && !errors.As(err, &partial) {
			g.lg("err", err).Errorf("gateway: bus events: %v", err)
			http.Error(w, "couldn't read bus events", http.StatusInternalServerError)
			return
		}
		writeBusJSON(w, http.StatusOK, busListBody("events", evs, partial))

	case busAPIConsumers:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		cons, err := g.bus.Consumers(ctx, strings.TrimSpace(r.URL.Query().Get("stream")))
		if err != nil {
			g.lg("err", err).Errorf("gateway: bus consumers: %v", err)
			http.Error(w, "couldn't read bus consumers", http.StatusInternalServerError)
			return
		}
		writeBusJSON(w, http.StatusOK, map[string]any{"consumers": cons})

	case busAPIDLQPath:
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		limit := 50
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				http.Error(w, "limit must be a positive integer", http.StatusBadRequest)
				return
			}
			limit = n
		}
		entries, err := g.bus.DLQList(ctx, strings.TrimSpace(r.URL.Query().Get("app")), limit)
		var partial *bus.PartialError
		if err != nil && !errors.As(err, &partial) {
			g.lg("err", err).Errorf("gateway: bus dlq list: %v", err)
			http.Error(w, "couldn't read dead letters", http.StatusInternalServerError)
			return
		}
		writeBusJSON(w, http.StatusOK, busListBody("entries", entries, partial))

	case busAPIDLQReplay:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, busMaxAPIBody)).Decode(&body); err != nil {
			http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
			return
		}
		res, err := g.bus.DLQReplay(ctx, body.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeBusJSON(w, http.StatusOK, res)

	case busAPIPublishPath:
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req bus.PublishRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, busMaxAPIBody)).Decode(&req); err != nil {
			http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
			return
		}
		res, err := g.bus.Publish(ctx, req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeBusJSON(w, http.StatusCreated, res)

	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

// serveBusTailAPI streams live CloudEvents over Server-Sent Events.
func (g *Gateway) serveBusTailAPI(rw http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		removeAccessTokens(r.Header)
		rw.Header().Set("Allow", http.MethodGet)
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w := &jsonErrors{ResponseWriter: rw}
	apiHeaders(w.Header())
	a, ok := g.logsCaller(w, r, "bus tail API", true)
	if !ok {
		return
	}
	if a.scope != nil {
		http.Error(w, "an unscoped admin token is required for the event bus API", http.StatusForbidden)
		return
	}
	a.passed()

	subject := strings.TrimSpace(r.URL.Query().Get("subject"))
	if subject == "" {
		subject = "outpost.>"
	}
	if err := bus.ValidatePattern(subject); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			http.Error(w, "limit must be a non-negative integer", http.StatusBadRequest)
			return
		}
		limit = min(n, busMaxTailLimit)
	}
	ctx := r.Context()
	var cancel context.CancelFunc
	if raw := strings.TrimSpace(r.URL.Query().Get("timeout")); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			http.Error(w, "timeout must be a positive duration such as 5s", http.StatusBadRequest)
			return
		}
		ctx, cancel = context.WithTimeout(ctx, min(d, busMaxTailTimeout))
		defer cancel()
	}

	flusher, ok := rw.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	rw.Header().Set("Content-Type", "text/event-stream")
	rw.Header().Set("Cache-Control", "no-store")
	rw.Header().Set("X-Content-Type-Options", "nosniff")
	rw.WriteHeader(http.StatusOK)
	_, _ = rw.Write([]byte(": connected\n\n"))
	flusher.Flush()

	count := 0
	tailCtx, stopTail := context.WithCancel(ctx)
	defer stopTail()

	evCh := make(chan bus.EventRecord, 64)
	go func() {
		defer close(evCh)
		_ = g.bus.Tail(tailCtx, subject, func(rec bus.EventRecord) error {
			select {
			case evCh <- rec:
				return nil
			case <-tailCtx.Done():
				return tailCtx.Err()
			}
		})
	}()

	ping := time.NewTicker(busTailHeartbeat)
	defer ping.Stop()
	for {
		select {
		case <-tailCtx.Done():
			return
		case <-ping.C:
			if _, err := rw.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case rec, open := <-evCh:
			if !open {
				return
			}
			b, err := json.Marshal(rec)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(rw, "event: cloudevent\ndata: %s\n\n", b); err != nil {
				return
			}
			flusher.Flush()
			count++
			if limit > 0 && count >= limit {
				return
			}
		}
	}
}

func parseBusEventQuery(v url.Values) (bus.EventQuery, error) {
	q := bus.EventQuery{
		Stream:   strings.TrimSpace(v.Get("stream")),
		Subject:  strings.TrimSpace(v.Get("subject")),
		User:     strings.TrimSpace(v.Get("user")),
		Type:     strings.TrimSpace(v.Get("type")),
		Contains: v.Get("q"),
		Limit:    50,
	}
	if raw := strings.TrimSpace(v.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return q, errors.New("limit must be a positive integer")
		}
		q.Limit = min(n, 500)
	}
	if s := strings.TrimSpace(v.Get("since")); s != "" {
		t, err := parseSince(s, time.Now())
		if err != nil {
			return q, err
		}
		q.Since = t
	}
	if s := strings.TrimSpace(v.Get("until")); s != "" {
		t, err := parseSince(s, time.Now())
		if err != nil {
			return q, err
		}
		q.Until = t
	}
	return q, nil
}

// busListBody is a list reply, with "partial" saying how far back a browse
// that ran out of time got: the list then holds only the newest matches.
func busListBody(key string, list any, partial *bus.PartialError) map[string]any {
	body := map[string]any{key: list}
	if partial != nil {
		body["partial"] = partial
	}
	return body
}

func writeBusJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}

// --- Web UI (/bus) ---

type busView struct {
	URL       string
	Running   bool
	Notice    string
	FormError string // the page as a whole, or the event search
	// PubError and ReplayError belong to their own forms, and are shown
	// inside them: on a phone the top of the page is screens away.
	PubError    string
	ReplayError string
	// ReplayID is the dead letter a replay failed for: its error shows in
	// that row's confirm, opened, unless the row is gone (ReplayOrphan).
	ReplayID     string
	ReplayOrphan bool
	// Filtered is whether any event filter is set, for a way back to all.
	Filtered bool
	// Each section's own read failure, shown in that section: an empty
	// list must never stand in for "couldn't read it".
	OverviewError  string
	ConsumersError string
	DLQError       string
	// EventsThrough and DLQThrough, when set, are how far back a browse that
	// ran out of time got: the lists hold only matches newer than that.
	EventsThrough uint64
	DLQThrough    uint64
	// FilterField and PubField name the field an error belongs to, so it
	// can be marked aria-invalid: "subject", "limit" or "data".
	FilterField string
	PubField    string
	// LimitText echoes what was typed for Events when it couldn't be read.
	LimitText string
	// Kept is how long the events stream keeps an event, for the lede.
	Kept      string
	Streams   []busStreamRow
	Consumers []busConsumerRow
	Events    []busEventRow
	DLQ       []busDLQRow
	// DLQGroups is DLQ with runs of the same subject and app together, so
	// four dead letters of one kind read as one heading over four items.
	DLQGroups []busDLQGroup
	// DeadTotal is every dead letter, not only the ones listed.
	DeadTotal int
	// Self is this view's URL, for Refresh, without a notice's keys.
	Self string
	// Known subjects, users and types, offered as the filters are typed.
	KnownSubjects []string
	KnownUsers    []string
	KnownTypes    []string
	// Waiting is every consumer's undelivered events, for the summary line.
	Waiting uint64
	// More opens the folded filters when one of them is set, as on /logs.
	More bool

	// Current search filters.
	Subject  string
	User     string
	Type     string
	Contains string
	Limit    int
	Tail     bool
	TailURL  string

	// Publish form values.
	PubSubject   string
	PubUser      string
	PubType      string
	PubSubjectID string
	PubData      string
}

type busStreamRow struct {
	Name      string
	Subjects  string
	Messages  uint64
	Bytes     string
	Consumers int
	Retention string
}

type busConsumerRow struct {
	Name        string
	App         string
	Filter      string
	Delivered   uint64
	Pending     uint64
	AckPending  int
	Redelivered int
	MaxDeliver  int
	Dead        int  // its dead letters
	DeadMore    bool // Dead is a floor: there were more than could be counted
}

// Behind is whether the subscription has events not yet handled.
func (c busConsumerRow) Behind() bool { return c.Pending > 0 || c.AckPending > 0 }

type busEventRow struct {
	Sequence uint64
	When     string
	Stamp    string // RFC 3339, for <time datetime>
	Subject  string
	User     string
	Type     string
	ID       string
	Data     string
	// TypeShown is Type, or empty when it only repeats the subject (the
	// default <subject>.v1), so each row doesn't say its subject twice.
	TypeShown string
	// Short is Data cut to a line or two when it's long; the whole of it
	// folds beneath, so fifty large payloads aren't a wall.
	Short string
	// IDShort is the event id's first 8 characters, as dead letters show it,
	// so an event and its dead letter can be matched.
	IDShort string
	// SentAt is the event's own time when the row was replayed: the row is
	// placed and timed by when it went back on the bus, and says so.
	SentAt string
}

// busDataShort is how much of an event's data shows before it folds.
const busDataShort = 240

type busDLQRow struct {
	ID              string
	App             string
	Consumer        string
	OriginalSubject string
	Deliveries      uint64
	FailedAt        string
	EventID         string
	EventShort      string // EventID's first 8 characters, the whole in a title
	Data            string
	Short           string
	Reason          string // the app's own words, when it refused the event
}

// busDLQGroup is a run of dead letters with one subject and app.
type busDLQGroup struct {
	Subject string
	App     string
	Entries []busDLQRow
}

// busIDToken is what an event id shown back in a notice may look like.
var busIDToken = regexp.MustCompile(`^[A-Za-z0-9_-]{1,36}$`)

// busDisplayData is an event's JSON as people read it: Go's encoder writes
// <, > and & as \u003c, \u003e and \u0026, which is safe but unreadable,
// and the page escapes for HTML on output anyway. A backslash that is
// itself escaped (\\u003c) is left alone.
func busDisplayData(data string) string {
	if !strings.Contains(data, `\u00`) {
		return data
	}
	var b strings.Builder
	for i := 0; i < len(data); i++ {
		if data[i] == '\\' && i+1 < len(data) {
			if data[i+1] == 'u' && i+6 <= len(data) {
				switch data[i+2 : i+6] {
				case "003c", "003C":
					b.WriteByte('<')
					i += 5
					continue
				case "003e", "003E":
					b.WriteByte('>')
					i += 5
					continue
				case "0026":
					b.WriteByte('&')
					i += 5
					continue
				}
			}
			// Any other escape, \\ included, is copied whole so its second
			// character isn't read as the start of another.
			b.WriteByte(data[i])
			b.WriteByte(data[i+1])
			i++
			continue
		}
		b.WriteByte(data[i])
	}
	return b.String()
}

// busShortData is data cut to busDataShort characters, or "" when it fits.
func busShortData(data string) string {
	if r := []rune(data); len(r) > busDataShort {
		return string(r[:busDataShort]) + "…"
	}
	return ""
}

// These say in people's words what a field the page couldn't use should
// look like. They're shown as they are, so they're sentences, not errors.
const (
	msgBusSubjectPattern = "A subject starts with outpost. and is words joined by dots, such as outpost.sous.> (* stands for one word, > for the rest)."
	msgBusPubSubject     = "A subject is outpost.<app>.<thing>.<action>, such as outpost.sous.recipe.created: words joined by dots, with no spaces or wildcards."
	msgBusPubData        = "Data has to be JSON, such as {\"n\": 1}. Check for a missing quote or comma."
	msgBusLimit          = "Events is how many to show, a number from 1 to 500."
)

func (g *Gateway) busPage(w http.ResponseWriter, r *http.Request) {
	u, ok := g.adminUser(w, r, busPagePath, "Only an admin can inspect the event bus.")
	if !ok {
		return
	}
	v := busView{}
	switch r.URL.Query().Get("done") {
	case "replayed":
		v.Notice = "Replayed dead-letter event back to the bus."
		// The redirect names what was replayed; only a real subject and an
		// id-shaped token are repeated, so a crafted link can't put words
		// of its own in the notice.
		q := r.URL.Query()
		if subj := q.Get("replayed"); bus.ValidateSubject(subj) == nil {
			v.Notice = "Replayed " + subj
			if ev := q.Get("replayed_event"); busIDToken.MatchString(ev) {
				v.Notice += " (event " + ev + ")"
			}
			v.Notice += " to every app subscribed to it."
		}
	case "published":
		v.Notice = "Published test event to the bus."
	}
	g.renderBus(w, r, u, http.StatusOK, v)
}

func (g *Gateway) busSubmit(w http.ResponseWriter, r *http.Request) {
	if !g.sameOrigin(r) {
		g.crossOrigin(w, r)
		return
	}
	u, ok := g.adminUser(w, r, busPagePath, "Only an admin can manage the event bus.")
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "The form couldn't be read. Try again.", busPagePath, "Back to Event bus")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	switch r.PostForm.Get("action") {
	case "replay":
		id := strings.TrimSpace(r.PostForm.Get("id"))
		res, err := g.bus.DLQReplay(ctx, id)
		if err != nil {
			msg := err.Error()
			if strings.Contains(msg, "not found") {
				msg = "That dead letter is gone: it may already have been replayed."
			}
			g.renderBus(w, r, u, http.StatusBadRequest, busView{ReplayError: msg, ReplayID: id})
			return
		}
		// Not "subject": that's the events filter, and a replay shouldn't
		// quietly narrow the list.
		done := url.Values{"done": {"replayed"}, "replayed": {res.Subject}, "replayed_event": {busShortID(res.EventID)}}
		http.Redirect(w, r, busPagePath+"?"+done.Encode()+"#dead", http.StatusSeeOther)
	case "publish":
		req := bus.PublishRequest{
			Subject:   strings.TrimSpace(r.PostForm.Get("pub_subject")),
			User:      strings.TrimSpace(r.PostForm.Get("pub_user")),
			Type:      strings.TrimSpace(r.PostForm.Get("pub_type")),
			SubjectID: strings.TrimSpace(r.PostForm.Get("pub_subject_id")),
		}
		rawData := strings.TrimSpace(r.PostForm.Get("pub_data"))
		if rawData == "" {
			rawData = "{}"
		}
		req.Data = json.RawMessage(rawData)
		// The common mistakes are checked here first so the error can say
		// which field it is and how to put it right.
		msg, field := "", ""
		switch {
		case bus.ValidateSubject(req.Subject) != nil:
			msg, field = msgBusPubSubject, "subject"
		case !json.Valid(req.Data):
			msg, field = msgBusPubData, "data"
		default:
			if _, err := g.bus.Publish(ctx, req); err != nil {
				msg = err.Error()
			}
		}
		if msg != "" {
			g.renderBus(w, r, u, http.StatusBadRequest, busView{
				PubError:     msg,
				PubField:     field,
				PubSubject:   req.Subject,
				PubUser:      req.User,
				PubType:      req.Type,
				PubSubjectID: req.SubjectID,
				PubData:      rawData,
			})
			return
		}
		http.Redirect(w, r, busPagePath+"?done=published", http.StatusSeeOther)
	default:
		http.Redirect(w, r, busPagePath, http.StatusSeeOther)
	}
}

func (g *Gateway) renderBus(w http.ResponseWriter, r *http.Request, u auth.User, status int, v busView) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	raw := r.URL.Query()
	q, qerr := parseBusEventQuery(raw)
	msg, field := "", ""
	switch {
	case qerr != nil && strings.TrimSpace(raw.Get("limit")) != "" && strings.HasPrefix(qerr.Error(), "limit"):
		msg, field = msgBusLimit, "limit"
	case qerr != nil:
		msg = qerr.Error()
	case q.Subject != "" && bus.ValidatePattern(q.Subject) != nil:
		// Checked here rather than in parseBusEventQuery, which the JSON
		// API shares: an operator's typo should say so, not read as "no
		// events match".
		msg, field = msgBusSubjectPattern, "subject"
	}
	searchable := msg == ""
	if msg != "" && v.FormError == "" {
		v.FormError = msg
		v.FilterField = field
	}
	if msg != "" && status == http.StatusOK {
		// A filter the page can't use is a bad request, as on /logs and
		// the publish form; the page still renders, with the error.
		status = http.StatusBadRequest
	}
	// What was typed comes back as typed, even when it couldn't be used.
	v.Subject = strings.TrimSpace(raw.Get("subject"))
	v.User = strings.TrimSpace(raw.Get("user"))
	v.Type = strings.TrimSpace(raw.Get("type"))
	v.Contains = raw.Get("q")
	v.Limit = q.Limit
	if field == "limit" {
		v.LimitText = strings.TrimSpace(raw.Get("limit"))
	}
	v.More = v.Type != "" || v.Contains != "" || raw.Get("limit") != ""
	v.Filtered = v.More || v.Subject != "" || v.User != ""
	v.Tail = raw.Get("tail") == "1"
	// The tail streams by subject; bus.js holds back what the other filters
	// would leave out. With a filter it couldn't read, there's no tail at
	// all, or it would fill the list the page left empty on purpose.
	if searchable {
		tailSubj := q.Subject
		if tailSubj == "" {
			tailSubj = "outpost.>"
		}
		v.TailURL = busAPITailPath + "?subject=" + url.QueryEscape(tailSubj)
	}
	if v.PubData == "" {
		v.PubData = `{"hello":"world"}`
	}
	self := url.Values{}
	for k, vals := range raw {
		switch k {
		case "done", "replayed", "replayed_event":
		default:
			self[k] = vals
		}
	}
	v.Self = busPagePath
	if len(self) > 0 {
		v.Self += "?" + self.Encode()
	}

	if ov, err := g.bus.Overview(ctx); err == nil {
		v.URL = ov.URL
		v.Running = ov.Running
		for _, st := range ov.Streams {
			v.Streams = append(v.Streams, busStreamRow{
				Name:      st.Name,
				Subjects:  strings.Join(st.Subjects, ", "),
				Messages:  st.Messages,
				Bytes:     humanBusBytes(st.Bytes),
				Consumers: st.Consumers,
				Retention: humanBusRetention(st.MaxAge),
			})
			if st.Name == bus.StreamEvents {
				v.Kept = humanBusKept(st.MaxAge)
			}
			if st.Name == bus.StreamDLQ {
				v.DeadTotal = int(st.Messages)
			}
		}
	} else {
		v.OverviewError = err.Error()
	}

	if cons, err := g.bus.Consumers(ctx, bus.StreamEvents); err == nil {
		for _, ci := range cons {
			v.Consumers = append(v.Consumers, busConsumerRow{
				Name:        ci.Name,
				App:         ci.App,
				Filter:      ci.FilterSubject,
				Delivered:   ci.Delivered,
				Pending:     ci.NumPending,
				AckPending:  ci.NumAckPending,
				Redelivered: ci.NumRedelivered,
				MaxDeliver:  ci.MaxDeliver,
			})
			v.Waiting += ci.NumPending
		}
	} else {
		v.ConsumersError = err.Error()
	}

	if !searchable {
		// Nothing is searched with a filter the page couldn't read, so an
		// unfiltered list can't pass for the answer.
	} else if evs, err := g.bus.Events(ctx, q); err == nil || errors.As(err, new(*bus.PartialError)) {
		var partial *bus.PartialError
		if errors.As(err, &partial) {
			v.EventsThrough = partial.Through
		}
		for _, rec := range evs {
			ts := rec.PublishedAt
			if !rec.Event.Time.IsZero() {
				ts = rec.Event.Time
			}
			data := strings.TrimSpace(string(rec.Event.Data))
			if data == "" {
				data = rec.Raw
			}
			if rec.ReplayedFrom != "" && !rec.PublishedAt.IsZero() {
				// A replay keeps the original's time; listed by when it went
				// back on the bus, it's timed that way too, or it would read
				// as older than the rows below it.
				ts = rec.PublishedAt
			}
			row := busEventRow{
				Sequence: rec.Sequence,
				When:     ts.Local().Format("2006-01-02 15:04:05"),
				Stamp:    ts.Format(time.RFC3339),
				Subject:  rec.Subject,
				User:     rec.Event.OutpostUser,
				Type:     rec.Event.Type,
				ID:       rec.Event.ID,
				IDShort:  busShortID(rec.Event.ID),
				Data:     busDisplayData(data),
			}
			if rec.ReplayedFrom != "" {
				sent := rec.Event.Time
				if sent.IsZero() {
					sent = rec.PublishedAt
				}
				row.SentAt = sent.Local().Format("2006-01-02 15:04:05")
			}
			// From the readable form, as the dead letters' is: cut from the
			// raw JSON, the preview would show \u003c where the whole shows <.
			row.Short = busShortData(row.Data)
			if row.Type != row.Subject+".v1" {
				row.TypeShown = row.Type
			}
			v.Events = append(v.Events, row)
		}
	}

	if dlq, err := g.bus.DLQList(ctx, "", busDLQShown); err == nil || errors.As(err, new(*bus.PartialError)) {
		var partial *bus.PartialError
		if errors.As(err, &partial) {
			v.DLQThrough = partial.Through
		}
		for _, e := range dlq {
			v.DLQ = append(v.DLQ, busDLQRow{
				ID:              e.ID,
				App:             e.App,
				Consumer:        e.Consumer,
				OriginalSubject: e.OriginalSubject,
				Deliveries:      e.Deliveries,
				FailedAt:        e.FailedAt.Local().Format("2006-01-02 15:04:05"),
				EventID:         e.Event.ID,
				EventShort:      busShortID(e.Event.ID),
				Data:            busDisplayData(busDLQData(e)),
				Reason:          e.Reason,
			})
			v.DLQ[len(v.DLQ)-1].Short = busShortData(v.DLQ[len(v.DLQ)-1].Data)
		}
	} else {
		v.DLQError = err.Error()
	}
	dead := map[string]int{}
	v.ReplayOrphan = v.ReplayError != ""
	for _, d := range v.DLQ {
		dead[d.Consumer]++
		if d.ID == v.ReplayID {
			v.ReplayOrphan = false
		}
		if n := len(v.DLQGroups); n > 0 && v.DLQGroups[n-1].Subject == d.OriginalSubject && v.DLQGroups[n-1].App == d.App {
			v.DLQGroups[n-1].Entries = append(v.DLQGroups[n-1].Entries, d)
		} else {
			v.DLQGroups = append(v.DLQGroups, busDLQGroup{Subject: d.OriginalSubject, App: d.App, Entries: []busDLQRow{d}})
		}
	}
	// The page lists the newest 50; past that, a subscription's own count
	// comes from one wider read of the dead letters, so "50+" isn't put on
	// one that has three. One read, not one per app: DLQList walks the
	// stream back from the newest, and an app with few dead letters would
	// have it walk the whole stream on every page load.
	v.DeadTotal = max(v.DeadTotal, len(v.DLQ))
	more := false
	if len(v.DLQ) >= busDLQShown {
		if entries, err := g.bus.DLQList(ctx, "", busDLQCount); err != nil {
			more = true // the page's count stands, as a floor
		} else {
			n := map[string]int{}
			for _, e := range entries {
				n[e.Consumer]++
			}
			for name, k := range n {
				dead[name] = max(dead[name], k)
			}
			more = len(entries) >= busDLQCount
		}
	}
	for i := range v.Consumers {
		c := &v.Consumers[i]
		c.Dead = dead[c.Name]
		c.DeadMore = c.Dead > 0 && more
	}

	v.KnownSubjects, v.KnownTypes = busKnown(v)
	if users, err := g.auth.ListUsers(); err == nil {
		for _, u := range users {
			v.KnownUsers = append(v.KnownUsers, u.Username)
		}
		sort.Strings(v.KnownUsers)
	}

	g.render(w, r, status, "bus", pageData{
		Title: "Event bus",
		Who:   displayName(u),
		Admin: u.Admin,
		Bus:   &v,
	})
}

// How many dead letters the page lists, and how many it reads to count each
// subscription's when the list is full (DLQList's own ceiling).
const (
	busDLQShown = 50
	busDLQCount = 500
)

// busKnown is the subjects and types the page has seen, to offer as the
// filters are typed: every subscription's filter, then the events' own.
func busKnown(v busView) (subjects, types []string) {
	seenS, seenT := map[string]bool{"outpost.>": true}, map[string]bool{}
	subjects = []string{"outpost.>"}
	add := func(s string) {
		if s != "" && !seenS[s] {
			seenS[s] = true
			subjects = append(subjects, s)
		}
	}
	for _, c := range v.Consumers {
		add(c.Filter)
	}
	for _, e := range v.Events {
		add(e.Subject)
		if e.Type != "" && !seenT[e.Type] {
			seenT[e.Type] = true
			types = append(types, e.Type)
		}
	}
	for _, d := range v.DLQ {
		add(d.OriginalSubject)
	}
	sort.Strings(subjects[1:])
	sort.Strings(types)
	return subjects, types
}

// busShortID is an event id's first 8 characters: enough to tell rows apart.
func busShortID(id string) string {
	if r := []rune(id); len(r) > 8 {
		return string(r[:8])
	}
	return id
}

// busDLQData is a dead letter's payload as the event rows show theirs.
func busDLQData(e bus.DLQEntry) string {
	if d := strings.TrimSpace(string(e.Event.Data)); d != "" {
		return d
	}
	return e.Raw
}

// humanBusKept is a retention in words for a sentence: "a week", "3 days".
func humanBusKept(d time.Duration) string {
	switch days := int(d.Hours() / 24); {
	case d <= 0:
		return "until there's no room"
	case days == 7:
		return "a week"
	case days == 1:
		return "a day"
	case days > 1 && d%(24*time.Hour) == 0:
		return fmt.Sprintf("%d days", days)
	default:
		return humanBusRetention(d)
	}
}

func humanBusBytes(b uint64) string {
	switch {
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func humanBusRetention(d time.Duration) string {
	if d <= 0 {
		return "unlimited"
	}
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
	return d.String()
}
