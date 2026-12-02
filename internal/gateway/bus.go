package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
		if err != nil {
			g.lg("err", err).Errorf("gateway: bus events: %v", err)
			http.Error(w, "couldn't read bus events", http.StatusInternalServerError)
			return
		}
		writeBusJSON(w, http.StatusOK, map[string]any{"events": evs})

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
		if err != nil {
			g.lg("err", err).Errorf("gateway: bus dlq list: %v", err)
			http.Error(w, "couldn't read dead letters", http.StatusInternalServerError)
			return
		}
		writeBusJSON(w, http.StatusOK, map[string]any{"entries": entries})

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
	if !strings.HasPrefix(subject, "outpost.") {
		http.Error(w, "subject must start with \"outpost.\"", http.StatusBadRequest)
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
	FormError string
	Streams   []busStreamRow
	Consumers []busConsumerRow
	Events    []busEventRow
	DLQ       []busDLQRow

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
}

type busEventRow struct {
	Sequence uint64
	When     string
	Subject  string
	User     string
	Type     string
	ID       string
	Data     string
}

type busDLQRow struct {
	ID              string
	App             string
	Consumer        string
	OriginalSubject string
	Deliveries      uint64
	FailedAt        string
	EventID         string
}

func (g *Gateway) busPage(w http.ResponseWriter, r *http.Request) {
	u, ok := g.adminUser(w, r, busPagePath, "Only an admin can inspect the event bus.")
	if !ok {
		return
	}
	v := busView{}
	switch r.URL.Query().Get("done") {
	case "replayed":
		v.Notice = "Replayed dead-letter event back to the bus."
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
		g.message(w, r, http.StatusBadRequest, "That didn't go through", "The form couldn't be read. Try again.", busPagePath, "Back to Event Bus")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	switch r.PostForm.Get("action") {
	case "replay":
		id := strings.TrimSpace(r.PostForm.Get("id"))
		if _, err := g.bus.DLQReplay(ctx, id); err != nil {
			g.renderBus(w, r, u, http.StatusBadRequest, busView{FormError: err.Error()})
			return
		}
		http.Redirect(w, r, busPagePath+"?done=replayed", http.StatusSeeOther)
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
		if _, err := g.bus.Publish(ctx, req); err != nil {
			g.renderBus(w, r, u, http.StatusBadRequest, busView{
				FormError:    err.Error(),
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

	q, qerr := parseBusEventQuery(r.URL.Query())
	if qerr != nil && v.FormError == "" {
		v.FormError = qerr.Error()
		q = bus.EventQuery{Limit: 50}
	}
	v.Subject = q.Subject
	v.User = q.User
	v.Type = q.Type
	v.Contains = q.Contains
	v.Limit = q.Limit
	v.Tail = r.URL.Query().Get("tail") == "1"
	tailSubj := q.Subject
	if tailSubj == "" {
		tailSubj = "outpost.>"
	}
	v.TailURL = busAPITailPath + "?subject=" + url.QueryEscape(tailSubj)
	if v.PubData == "" {
		v.PubData = `{"hello":"world"}`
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
		}
	} else if v.FormError == "" {
		v.FormError = err.Error()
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
		}
	}

	if evs, err := g.bus.Events(ctx, q); err == nil {
		for _, rec := range evs {
			ts := rec.PublishedAt
			if !rec.Event.Time.IsZero() {
				ts = rec.Event.Time
			}
			data := strings.TrimSpace(string(rec.Event.Data))
			if data == "" {
				data = rec.Raw
			}
			v.Events = append(v.Events, busEventRow{
				Sequence: rec.Sequence,
				When:     ts.Local().Format("2006-01-02 15:04:05"),
				Subject:  rec.Subject,
				User:     rec.Event.OutpostUser,
				Type:     rec.Event.Type,
				ID:       rec.Event.ID,
				Data:     data,
			})
		}
	}

	if dlq, err := g.bus.DLQList(ctx, "", 50); err == nil {
		for _, e := range dlq {
			v.DLQ = append(v.DLQ, busDLQRow{
				ID:              e.ID,
				App:             e.App,
				Consumer:        e.Consumer,
				OriginalSubject: e.OriginalSubject,
				Deliveries:      e.Deliveries,
				FailedAt:        e.FailedAt.Local().Format("2006-01-02 15:04:05"),
				EventID:         e.Event.ID,
			})
		}
	}

	g.render(w, r, status, "bus", pageData{
		Title: "Event Bus",
		Who:   displayName(u),
		Admin: u.Admin,
		Bus:   &v,
	})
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
