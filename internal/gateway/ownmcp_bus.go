package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

var busMutating = map[string]any{"readOnlyHint": false, "openWorldHint": false}

func ownMCPBusTools() []map[string]any {
	return []map[string]any{
		{
			"name":        "bus_streams",
			"title":       "List bus streams",
			"description": "Lists the event bus JetStream streams and bus status.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"annotations": readOnly,
		},
		{
			"name":        "bus_events",
			"title":       "Browse and search bus events",
			"description": "Browses and searches CloudEvents stored in the event bus, newest first.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"stream":   map[string]any{"type": "string", "description": "Stream name (default OUTPOST)."},
					"subject":  map[string]any{"type": "string", "description": "NATS subject pattern, e.g. outpost.domestique.>."},
					"user":     map[string]any{"type": "string", "description": "Filter by CloudEvents outpostuser extension."},
					"type":     map[string]any{"type": "string", "description": "Filter by CloudEvents type."},
					"contains": map[string]any{"type": "string", "description": "Case-insensitive substring match over event JSON."},
					"since":    map[string]any{"type": "string", "description": "Only events after this RFC 3339 time or duration (e.g. 15m)."},
					"until":    map[string]any{"type": "string", "description": "Only events before this RFC 3339 time or duration."},
					"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 500, "default": 50, "description": "Maximum events to return."},
				},
			},
			"annotations": readOnly,
		},
		{
			"name":        "bus_tail",
			"title":       "Tail live bus events",
			"description": "Listens for live CloudEvents matching subject for up to timeout_seconds or until limit events arrive.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"subject":         map[string]any{"type": "string", "default": "outpost.>", "description": "NATS subject filter starting with outpost."},
					"limit":           map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 10, "description": "Stop after receiving this many live events."},
					"timeout_seconds": map[string]any{"type": "integer", "minimum": 1, "maximum": 30, "default": 5, "description": "Maximum seconds to wait for live events."},
				},
			},
			"annotations": readOnly,
		},
		{
			"name":        "bus_consumers",
			"title":       "Inspect bus consumers and lag",
			"description": "Lists durable JetStream consumers and their pending lag for a stream (default OUTPOST).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"stream": map[string]any{"type": "string", "default": bus.StreamEvents, "description": "Stream name (default OUTPOST)."},
				},
			},
			"annotations": readOnly,
		},
		{
			"name":        "bus_dlq_list",
			"title":       "List dead-letter events",
			"description": "Lists dead letters: events an app failed to take within max deliveries, or refused with a reason, moved to outpost.dlq.<app>.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"app":   map[string]any{"type": "string", "description": "Optional app name to filter dead letters."},
					"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 500, "default": 50, "description": "Maximum dead letters to return."},
				},
			},
			"annotations": readOnly,
		},
		{
			"name":        "bus_dlq_replay",
			"title":       "Replay dead-letter event",
			"description": "Replays a dead-letter event back onto its original subject on the event bus.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "description": "Dead-letter ID, CloudEvents event ID, or DLQ stream sequence."},
				},
			},
			"annotations": busMutating,
		},
		{
			"name":        "bus_publish",
			"title":       "Publish test event",
			"description": "Publishes a CloudEvents 1.0 test event to the event bus.",
			"inputSchema": map[string]any{
				"type":     "object",
				"required": []string{"subject"},
				"properties": map[string]any{
					"subject":    map[string]any{"type": "string", "description": "Concrete subject: outpost.<app>.<object>.<action>."},
					"user":       map[string]any{"type": "string", "description": "Optional outpostuser extension value."},
					"type":       map[string]any{"type": "string", "description": "Optional CloudEvents type (default <subject>.v1)."},
					"source":     map[string]any{"type": "string", "description": "Optional CloudEvents source (default outpost/<app>)."},
					"subject_id": map[string]any{"type": "string", "description": "Optional CloudEvents subject (object ID)."},
					"data":       map[string]any{"description": "Optional JSON payload object or value."},
				},
			},
			"annotations": busMutating,
		},
	}
}

func (g *Gateway) ownMCPBusCall(ctx context.Context, a logsAccess, name string, raw json.RawMessage) (any, *rpcError, bool) {
	if !strings.HasPrefix(name, "bus_") {
		return nil, nil, false
	}
	if g.bus == nil {
		return toolResult("The event bus is not enabled on this Outpost.", nil, true), nil, true
	}
	if a.scope != nil {
		return toolResult("An unscoped admin token is required for event bus tools.", nil, true), nil, true
	}

	switch name {
	case "bus_streams":
		ov, err := g.bus.Overview(ctx)
		if err != nil {
			return toolResult("Couldn't list bus streams: "+err.Error(), nil, true), nil, true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Event bus %s (running=%t)\n", ov.URL, ov.Running)
		for _, st := range ov.Streams {
			fmt.Fprintf(&b, "- %s: %d msgs (%s), %d consumers, subjects=%s\n",
				st.Name, st.Messages, humanBusBytes(st.Bytes), st.Consumers, strings.Join(st.Subjects, ","))
		}
		return toolResult(strings.TrimSuffix(b.String(), "\n"), ov, false), nil, true

	case "bus_events":
		var args struct {
			Stream   string   `json:"stream"`
			Subject  string   `json:"subject"`
			User     string   `json:"user"`
			Type     string   `json:"type"`
			Contains string   `json:"contains"`
			Since    string   `json:"since"`
			Until    string   `json:"until"`
			Limit    *float64 `json:"limit"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &rpcError{rpcInvalidParams, "invalid arguments: " + err.Error()}, true
		}
		q := bus.EventQuery{
			Stream:   strings.TrimSpace(args.Stream),
			Subject:  strings.TrimSpace(args.Subject),
			User:     strings.TrimSpace(args.User),
			Type:     strings.TrimSpace(args.Type),
			Contains: args.Contains,
			Limit:    50,
		}
		if args.Limit != nil {
			n := int(*args.Limit)
			if n < 1 {
				return nil, &rpcError{rpcInvalidParams, "limit must be positive"}, true
			}
			q.Limit = min(n, 500)
		}
		if args.Since != "" {
			t, err := parseSince(args.Since, time.Now())
			if err != nil {
				return nil, &rpcError{rpcInvalidParams, err.Error()}, true
			}
			q.Since = t
		}
		if args.Until != "" {
			t, err := parseSince(args.Until, time.Now())
			if err != nil {
				return nil, &rpcError{rpcInvalidParams, err.Error()}, true
			}
			q.Until = t
		}
		evs, err := g.bus.Events(ctx, q)
		var partial *bus.PartialError
		if err != nil && !errors.As(err, &partial) {
			return toolResult("Couldn't browse bus events: "+err.Error(), nil, true), nil, true
		}
		var b strings.Builder
		if partial != nil {
			fmt.Fprintf(&b, "Only the newest matches: %v.\n", partial)
		}
		for _, r := range evs {
			fmt.Fprintf(&b, "#%d %s id=%s user=%s data=%s\n",
				r.Sequence, r.Subject, r.Event.ID, r.Event.OutpostUser, string(r.Event.Data))
		}
		text := strings.TrimSuffix(b.String(), "\n")
		if text == "" {
			text = "No matching events."
		}
		return toolResult(text, map[string]any{"events": evs}, false), nil, true

	case "bus_tail":
		var args struct {
			Subject        string   `json:"subject"`
			Limit          *float64 `json:"limit"`
			TimeoutSeconds *float64 `json:"timeout_seconds"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &rpcError{rpcInvalidParams, "invalid arguments: " + err.Error()}, true
		}
		subject := strings.TrimSpace(args.Subject)
		if subject == "" {
			subject = "outpost.>"
		}
		limit := 10
		if args.Limit != nil {
			if n := int(*args.Limit); n >= 1 {
				limit = min(n, 100)
			}
		}
		wait := 5 * time.Second
		if args.TimeoutSeconds != nil {
			if n := int(*args.TimeoutSeconds); n >= 1 {
				wait = time.Duration(min(n, 30)) * time.Second
			}
		}
		tctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		errDone := errors.New("limit reached")
		var got []bus.EventRecord
		err := g.bus.Tail(tctx, subject, func(rec bus.EventRecord) error {
			got = append(got, rec)
			if len(got) >= limit {
				return errDone
			}
			return nil
		})
		if err != nil && !errors.Is(err, errDone) && tctx.Err() == nil {
			return toolResult("Couldn't tail bus: "+err.Error(), nil, true), nil, true
		}
		var b strings.Builder
		for _, r := range got {
			fmt.Fprintf(&b, "%s id=%s user=%s data=%s\n", r.Subject, r.Event.ID, r.Event.OutpostUser, string(r.Event.Data))
		}
		text := strings.TrimSuffix(b.String(), "\n")
		if text == "" {
			text = fmt.Sprintf("No live events matched %s within %s.", subject, wait)
		}
		return toolResult(text, map[string]any{"events": got}, false), nil, true

	case "bus_consumers":
		var args struct {
			Stream string `json:"stream"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &rpcError{rpcInvalidParams, "invalid arguments: " + err.Error()}, true
		}
		cons, err := g.bus.Consumers(ctx, strings.TrimSpace(args.Stream))
		if err != nil {
			return toolResult("Couldn't list consumers: "+err.Error(), nil, true), nil, true
		}
		var b strings.Builder
		for _, c := range cons {
			fmt.Fprintf(&b, "%s (app=%s filter=%s): delivered=%d pending=%d ack_pending=%d redelivered=%d\n",
				c.Name, c.App, c.FilterSubject, c.Delivered, c.NumPending, c.NumAckPending, c.NumRedelivered)
		}
		text := strings.TrimSuffix(b.String(), "\n")
		if text == "" {
			text = "No durable consumers."
		}
		return toolResult(text, map[string]any{"consumers": cons}, false), nil, true

	case "bus_dlq_list":
		var args struct {
			App   string   `json:"app"`
			Limit *float64 `json:"limit"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &rpcError{rpcInvalidParams, "invalid arguments: " + err.Error()}, true
		}
		limit := 50
		if args.Limit != nil && int(*args.Limit) >= 1 {
			limit = min(int(*args.Limit), 500)
		}
		entries, err := g.bus.DLQList(ctx, strings.TrimSpace(args.App), limit)
		var partial *bus.PartialError
		if err != nil && !errors.As(err, &partial) {
			return toolResult("Couldn't list dead letters: "+err.Error(), nil, true), nil, true
		}
		var b strings.Builder
		if partial != nil {
			fmt.Fprintf(&b, "Only the newest dead letters: %v.\n", partial)
		}
		for _, e := range entries {
			b.WriteString(busDLQLine(e))
			b.WriteByte('\n')
		}
		text := strings.TrimSuffix(b.String(), "\n")
		if text == "" {
			text = "No dead letters."
		}
		return toolResult(text, map[string]any{"entries": entries}, false), nil, true

	case "bus_dlq_replay":
		var args struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &rpcError{rpcInvalidParams, "invalid arguments: " + err.Error()}, true
		}
		res, err := g.bus.DLQReplay(ctx, args.ID)
		if err != nil {
			return toolResult("Couldn't replay dead letter: "+err.Error(), nil, true), nil, true
		}
		text := fmt.Sprintf("Replayed %s (event %s) to %s (seq %d).", res.DLQID, res.EventID, res.Subject, res.Sequence)
		return toolResult(text, res, false), nil, true

	case "bus_publish":
		var args struct {
			Subject   string          `json:"subject"`
			User      string          `json:"user"`
			Type      string          `json:"type"`
			Source    string          `json:"source"`
			SubjectID string          `json:"subject_id"`
			Data      json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &rpcError{rpcInvalidParams, "invalid arguments: " + err.Error()}, true
		}
		res, err := g.bus.Publish(ctx, bus.PublishRequest{
			Subject:   args.Subject,
			User:      args.User,
			Type:      args.Type,
			Source:    args.Source,
			SubjectID: args.SubjectID,
			Data:      args.Data,
		})
		if err != nil {
			return toolResult("Couldn't publish event: "+err.Error(), nil, true), nil, true
		}
		text := fmt.Sprintf("Published %s to %s (stream %s seq %d).", res.ID, res.Subject, res.Stream, res.Sequence)
		return toolResult(text, res, false), nil, true
	}
	return nil, nil, false
}

// busDLQLine is one dead letter as bus_dlq_list prints it. The reason is
// quoted, since an app wrote it and it may hold spaces or "=".
func busDLQLine(e bus.DLQEntry) string {
	line := fmt.Sprintf("%s app=%s subject=%s deliveries=%d event_id=%s",
		e.ID, e.App, e.OriginalSubject, e.Deliveries, e.Event.ID)
	if e.Reason != "" {
		line += " reason=" + strconv.Quote(e.Reason)
	}
	return line
}
