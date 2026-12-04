package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/sroberts/outpost/internal/bus"
)

// BusOps is the event bus API the dashboard uses. *ipc.Client satisfies it;
// a client without it has no Bus view.
type BusOps interface {
	BusStreams() (bus.Overview, error)
	BusEvents(q bus.EventQuery) ([]bus.EventRecord, error)
	BusTail(ctx context.Context, subject string) (<-chan bus.EventRecord, error)
	BusConsumers(stream string) ([]bus.ConsumerInfo, error)
	BusDLQList(app string, limit int) ([]bus.DLQEntry, error)
	BusDLQReplay(id string) (bus.ReplayResult, error)
	BusPublish(req bus.PublishRequest) (bus.PublishResult, error)
}

func (m Model) busOps() (BusOps, bool) { x, ok := m.client.(BusOps); return x, ok }
func hasBusOps(m Model) bool           { _, ok := m.busOps(); return ok }

// busState holds the Event Bus view's state.
type busState struct {
	overview  *bus.Overview
	consumers []bus.ConsumerInfo
	events    []bus.EventRecord
	dlq       []bus.DLQEntry
	err       error
	dlqCursor int
	query     bus.EventQuery

	tailing     bool
	tailSubject string
	tailCancel  context.CancelFunc
	tailCh      <-chan bus.EventRecord
}

type busMsg struct {
	overview  bus.Overview
	consumers []bus.ConsumerInfo
	events    []bus.EventRecord
	dlq       []bus.DLQEntry
	err       error
	// note says a browse ran out of time and shows only the newest matches.
	note string
}

type busTailStartMsg struct {
	subject string
	ch      <-chan bus.EventRecord
	cancel  context.CancelFunc
	err     error
}

type busTailEventMsg struct {
	ch   <-chan bus.EventRecord // the tail it came from, so a stopped one's last message is told apart
	rec  bus.EventRecord
	open bool
}

func (m Model) fetchBus() tea.Cmd {
	x, ok := m.busOps()
	if !ok {
		return nil
	}
	q := m.bs.query
	if q.Limit <= 0 {
		q.Limit = 25
	}
	return func() tea.Msg {
		ov, err := x.BusStreams()
		if err != nil {
			return busMsg{err: err}
		}
		cons, err := x.BusConsumers(bus.StreamEvents)
		if err != nil {
			return busMsg{overview: ov, err: err}
		}
		var notes []string
		var partial *bus.PartialError
		evs, err := x.BusEvents(q)
		if errors.As(err, &partial) {
			notes, err = append(notes, partial.Error()), nil
		}
		if err != nil {
			return busMsg{overview: ov, consumers: cons, err: err}
		}
		dlq, err := x.BusDLQList("", 25)
		if errors.As(err, &partial) {
			notes, err = append(notes, partial.Error()), nil
		}
		return busMsg{overview: ov, consumers: cons, events: evs, dlq: dlq, err: err, note: strings.Join(notes, "; ")}
	}
}

func (m Model) startBusTail(subject string) tea.Cmd {
	x, ok := m.busOps()
	if !ok {
		return nil
	}
	if strings.TrimSpace(subject) == "" {
		subject = "outpost.>"
	}
	parent := m.ctx
	return func() tea.Msg {
		tctx, cancel := context.WithCancel(parent)
		ch, err := x.BusTail(tctx, subject)
		if err != nil {
			cancel()
			return busTailStartMsg{subject: subject, err: err}
		}
		return busTailStartMsg{subject: subject, ch: ch, cancel: cancel}
	}
}

func nextBusTail(ch <-chan bus.EventRecord) tea.Cmd {
	return func() tea.Msg {
		rec, open := <-ch
		return busTailEventMsg{ch: ch, rec: rec, open: open}
	}
}

func (m Model) stopBusTail() Model {
	if m.bs.tailCancel != nil {
		m.bs.tailCancel()
	}
	m.bs.tailing = false
	m.bs.tailCancel = nil
	m.bs.tailCh = nil
	return m
}

func (m Model) updateBus(msg busMsg) Model {
	m.bs.err = msg.err
	if msg.err == nil {
		ov := msg.overview
		m.bs.overview = &ov
		m.bs.consumers = msg.consumers
		if !m.bs.tailing {
			m.bs.events = msg.events
		}
		m.bs.dlq = msg.dlq
		m.bs.dlqCursor = max(min(m.bs.dlqCursor, len(m.bs.dlq)-1), 0)
		if msg.note != "" {
			m.notice, m.noticeIsErr = msg.note, false
		}
	}
	return m
}

func (m Model) updateBusTailStart(msg busTailStartMsg) (Model, tea.Cmd) {
	if msg.err != nil {
		m.notice = fmt.Sprintf("bus tail %s: %v", msg.subject, msg.err)
		m.noticeIsErr = true
		return m, nil
	}
	// The tail is dialled off the update loop, so the view may have been
	// left before it connected; enterView already ran, and nothing else
	// would stop it, so it would hold a daemon connection until quit.
	if m.view != viewBus {
		msg.cancel()
		return m, nil
	}
	m = m.stopBusTail()
	m.bs.tailing = true
	m.bs.tailSubject = msg.subject
	m.bs.tailCh = msg.ch
	m.bs.tailCancel = msg.cancel
	m.notice = "tailing " + msg.subject + " (press t to stop)"
	m.noticeIsErr = false
	return m, nextBusTail(msg.ch)
}

func (m Model) updateBusTailEvent(msg busTailEventMsg) (Model, tea.Cmd) {
	// A tail that was stopped, or replaced by another, still delivers its
	// close (and maybe an event already read); neither may touch the current one.
	if msg.ch != m.bs.tailCh {
		return m, nil
	}
	if !msg.open || !m.bs.tailing || m.bs.tailCh == nil {
		m = m.stopBusTail()
		return m, nil
	}
	m.bs.events = append([]bus.EventRecord{msg.rec}, m.bs.events...)
	if len(m.bs.events) > 100 {
		m.bs.events = m.bs.events[:100]
	}
	return m, nextBusTail(m.bs.tailCh)
}

func (m Model) selectedDLQ() (bus.DLQEntry, bool) {
	if m.view != viewBus || len(m.bs.dlq) == 0 || m.bs.dlqCursor >= len(m.bs.dlq) {
		return bus.DLQEntry{}, false
	}
	return m.bs.dlq[m.bs.dlqCursor], true
}

func (m Model) handleBusKey(msg tea.KeyMsg) (Model, tea.Cmd, bool) {
	switch msg.String() {
	case "up", "k":
		m.bs.dlqCursor = max(m.bs.dlqCursor-1, 0)
		return m, nil, true
	case "down", "j":
		m.bs.dlqCursor = max(min(m.bs.dlqCursor+1, len(m.bs.dlq)-1), 0)
		return m, nil, true
	case "t":
		if m.bs.tailing {
			m = m.stopBusTail()
			m.notice = "stopped live tail"
			m.noticeIsErr = false
			return m, m.fetchBus(), true
		}
		subj := m.bs.query.Subject
		if subj == "" {
			subj = "outpost.>"
		}
		return m, m.startBusTail(subj), true
	case "f":
		next, cmd := m.openAction("bus-events")
		return next, cmd, true
	case "p":
		next, cmd := m.openAction("bus-publish")
		return next, cmd, true
	case "r":
		next, cmd := m.openAction("bus-dlq-replay")
		return next, cmd, true
	}
	return m, nil, false
}

func (m Model) busHelp(key func(k, what string) string, sep string) string {
	tailLabel := "tail"
	if m.bs.tailing {
		tailLabel = "stop tail"
	}
	parts := []string{
		key("t", tailLabel),
		key("f", "filter"),
		key("p", "publish"),
		key("r", "replay dlq"),
		key("tab", "views"),
		key(":", "commands"),
		key("q", "quit"),
	}
	return strings.Join(parts, sep)
}

func (m Model) busStreamsPane() []string {
	switch {
	case m.bs.err != nil:
		return []string{errorStyle.Render(m.bs.err.Error())}
	case m.bs.overview == nil:
		return []string{labelStyle.Render("loading…")}
	}
	ov := m.bs.overview
	state := errorStyle.Render("stopped")
	if ov.Running {
		state = statusStyle("running").Render("running")
	}
	lines := []string{labelStyle.Render(pad("broker", 10)) + valueStyle.Render(ov.URL) + "  " + state}
	rows := [][]string{{"STREAM", "MSGS", "CONSUMERS", "SUBJECTS"}}
	for _, st := range ov.Streams {
		rows = append(rows, []string{
			st.Name,
			fmt.Sprintf("%d", st.Messages),
			fmt.Sprintf("%d", st.Consumers),
			strings.Join(st.Subjects, ", "),
		})
	}
	lines = append(lines, paneLines(m.grid(rows, -1))...)
	return lines
}

func (m Model) busConsumersPane() []string {
	if len(m.bs.consumers) == 0 {
		return []string{labelStyle.Render("No durable consumers.")}
	}
	rows := [][]string{{"CONSUMER", "APP", "FILTER", "DELIVERED", "LAG"}}
	for _, c := range m.bs.consumers {
		rows = append(rows, []string{
			c.Name,
			c.App,
			c.FilterSubject,
			fmt.Sprintf("%d", c.Delivered),
			fmt.Sprintf("%d", c.NumPending),
		})
	}
	return paneLines(m.grid(rows, -1))
}

func (m Model) busEventsPane() []string {
	if len(m.bs.events) == 0 {
		if m.bs.tailing {
			return []string{labelStyle.Render("Waiting for live events on " + m.bs.tailSubject + "…")}
		}
		return []string{labelStyle.Render("No matching events.")}
	}
	rows := [][]string{{"TIME", "SUBJECT", "USER", "DATA"}}
	for _, r := range m.bs.events {
		ts := r.PublishedAt
		if !r.Event.Time.IsZero() {
			ts = r.Event.Time
		}
		// The subject and user are the publishing app's to write, as its
		// data is, escapes and all.
		user := plainText(r.Event.OutpostUser)
		if user == "" {
			user = "-"
		}
		data := strings.TrimSpace(string(r.Event.Data))
		if data == "" {
			data = r.Raw
		}
		rows = append(rows, []string{
			ts.Local().Format("15:04:05"),
			plainText(r.Subject),
			user,
			truncate(plainText(data), 48),
		})
	}
	return paneLines(m.grid(rows, -1))
}

func (m Model) busDLQPane() []string {
	if len(m.bs.dlq) == 0 {
		return []string{labelStyle.Render("No dead letters.")}
	}
	rows := [][]string{{"ID", "APP", "SUBJECT", "TRIES", "REASON"}}
	for _, d := range m.bs.dlq {
		// An app that refused the event said why; one that ran out of
		// tries didn't.
		reason := "-"
		if d.Reason != "" {
			reason = truncate(plainText(d.Reason), 32)
		}
		rows = append(rows, []string{
			truncate(plainText(d.ID), 14),
			plainText(d.App),
			plainText(d.OriginalSubject),
			fmt.Sprintf("%d", d.Deliveries),
			reason,
		})
	}
	return paneLines(m.grid(rows, m.bs.dlqCursor))
}

func (m Model) busBody(w, h int) []string {
	topH := min(max(h/3, 6), 10, h)
	bottomH := h - topH

	ws := split(w, 2)
	top := beside(
		box("event bus · streams", m.narrowed(ws[0]).busStreamsPane(), ws[0], topH, false, ""),
		box("consumers & lag", m.narrowed(ws[1]).busConsumersPane(), ws[1], topH, false, countNote(len(m.bs.consumers), "consumer")),
	)
	// Too short for the lower panes: drawing them anyway would run past the
	// body and push the header off the screen.
	if bottomH < 4 {
		return top
	}

	evTitle := "events"
	if m.bs.tailing {
		evTitle = "events · tailing " + m.bs.tailSubject
	} else if m.bs.query.Subject != "" {
		evTitle = "events · " + m.bs.query.Subject
	}
	bottom := beside(
		box(evTitle, m.narrowed(ws[0]).busEventsPane(), ws[0], bottomH, !m.bs.tailing && len(m.bs.dlq) == 0, countNote(len(m.bs.events), "event")),
		box("dead letters", m.narrowed(ws[1]).busDLQPane(), ws[1], bottomH, len(m.bs.dlq) > 0, countNote(len(m.bs.dlq), "dead letter")),
	)
	return append(top, bottom...)
}

func busActions() []action {
	return []action{
		{id: "bus-streams", group: "Event Bus", title: "bus streams", about: "list JetStream streams and bus status",
			needs: hasBusOps,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				return m.enterView(viewBus)
			}, covers: []string{"ipc:BusStreams", "cli:bus streams"}},
		{id: "bus-consumers", group: "Event Bus", title: "bus consumers", about: "inspect durable consumers and lag",
			needs: hasBusOps,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				return m.enterView(viewBus)
			}, covers: []string{"ipc:BusConsumers", "cli:bus consumers"}},
		{id: "bus-events", group: "Event Bus", title: "search bus events", about: "browse and filter CloudEvents on the bus",
			fields: []formField{
				optional("subject", "subject", "outpost.>"),
				optional("user", "user", "outpostuser"),
				optional("contains", "contains", "substring"),
			},
			prefill: func(m Model) vals {
				return vals{"subject": m.bs.query.Subject, "user": m.bs.query.User, "contains": m.bs.query.Contains}
			},
			needs: hasBusOps,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				m = m.stopBusTail()
				m.bs.query = bus.EventQuery{
					Subject:  strings.TrimSpace(v["subject"]),
					User:     strings.TrimSpace(v["user"]),
					Contains: strings.TrimSpace(v["contains"]),
					Limit:    25,
				}
				return m.enterView(viewBus)
			}, covers: []string{"ipc:BusEvents", "cli:bus events"}},
		{id: "bus-tail", group: "Event Bus", title: "tail live bus events", about: "stream live CloudEvents matching a subject",
			fields:  []formField{optional("subject", "subject", "outpost.>")},
			prefill: func(m Model) vals { return vals{"subject": "outpost.>"} },
			needs:   hasBusOps,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				next, enterCmd := m.enterView(viewBus)
				return next, tea.Batch(enterCmd, next.startBusTail(v["subject"]))
			}, covers: []string{"ipc:BusTail", "cli:bus tail"}},
		{id: "bus-dlq-list", group: "Event Bus", title: "list dead letters", about: "view dead-lettered events",
			needs: hasBusOps,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				return m.enterView(viewBus)
			}, covers: []string{"ipc:BusDLQList", "cli:bus dlq"}},
		{id: "bus-dlq-replay", group: "Event Bus", title: "replay dead letter", about: "republish a dead letter back onto the bus",
			fields: []formField{text("id", "dead letter id", "dlq id or event id")},
			prefill: func(m Model) vals {
				if d, ok := m.selectedDLQ(); ok {
					return vals{"id": d.ID}
				}
				return vals{}
			},
			needs: hasBusOps,
			confirm: func(v vals) string {
				return "Replay dead letter " + v["id"] + " back onto the event bus?"
			},
			run: func(m Model, v vals) (Model, tea.Cmd) {
				x, _ := m.busOps()
				return m, do("replay", v["id"], func() (string, error) {
					res, err := x.BusDLQReplay(v["id"])
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("replayed %s to %s (seq %d)", plainText(res.DLQID), plainText(res.Subject), res.Sequence), nil
				})
			}, covers: []string{"ipc:BusDLQReplay"}},
		{id: "bus-publish", group: "Event Bus", title: "publish test event", about: "publish a CloudEvents 1.0 test event",
			fields: []formField{
				text("subject", "subject", "outpost.<app>.<object>.<action>"),
				optional("user", "user", "outpostuser"),
				optional("data", "data (JSON)", `{"hello":"world"}`),
			},
			prefill: func(m Model) vals { return vals{"data": `{"hello":"world"}`} },
			needs:   hasBusOps,
			run: func(m Model, v vals) (Model, tea.Cmd) {
				x, _ := m.busOps()
				raw := strings.TrimSpace(v["data"])
				if raw == "" {
					raw = "{}"
				}
				return m, do("publish", v["subject"], func() (string, error) {
					res, err := x.BusPublish(bus.PublishRequest{
						Subject: strings.TrimSpace(v["subject"]),
						User:    strings.TrimSpace(v["user"]),
						Data:    json.RawMessage(raw),
					})
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("published %s to %s (seq %d)", res.ID, res.Subject, res.Sequence), nil
				})
			}, covers: []string{"ipc:BusPublish", "cli:bus publish"}},
	}
}
