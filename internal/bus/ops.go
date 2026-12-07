package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// StreamInfo summarizes a JetStream stream's configuration and live state.
type StreamInfo struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Subjects    []string      `json:"subjects"`
	Messages    uint64        `json:"messages"`
	Bytes       uint64        `json:"bytes"`
	FirstSeq    uint64        `json:"first_seq"`
	LastSeq     uint64        `json:"last_seq"`
	FirstTime   time.Time     `json:"first_time,omitzero"`
	LastTime    time.Time     `json:"last_time,omitzero"`
	Consumers   int           `json:"consumers"`
	MaxAge      time.Duration `json:"max_age"`
}

// Overview is the bus status and its streams.
type Overview struct {
	URL     string       `json:"url"`
	Running bool         `json:"running"`
	Streams []StreamInfo `json:"streams"`
}

// ConsumerInfo summarizes a durable JetStream consumer and its current lag.
type ConsumerInfo struct {
	Stream         string    `json:"stream"`
	Name           string    `json:"name"`
	App            string    `json:"app,omitempty"`
	FilterSubject  string    `json:"filter_subject"`
	Delivered      uint64    `json:"delivered"`
	AckFloor       uint64    `json:"ack_floor"`
	NumAckPending  int       `json:"num_ack_pending"`
	NumPending     uint64    `json:"num_pending"`
	NumRedelivered int       `json:"num_redelivered"`
	NumWaiting     int       `json:"num_waiting"`
	MaxDeliver     int       `json:"max_deliver"`
	Created        time.Time `json:"created"`
}

// EventRecord is a single event read from a stream or live tail.
type EventRecord struct {
	Stream      string    `json:"stream,omitempty"`
	Sequence    uint64    `json:"sequence,omitempty"`
	Subject     string    `json:"subject"`
	PublishedAt time.Time `json:"published_at"`
	// ReplayedFrom is the dead-letter id this copy was replayed from, so a
	// reader can tell a replay, whose event time is the original's, from a
	// new event.
	ReplayedFrom string `json:"replayed_from,omitempty"`
	Event        Event  `json:"event"`
	Raw          string `json:"raw,omitempty"`
}

// EventQuery filters browsed events.
type EventQuery struct {
	Stream   string    `json:"stream,omitempty"`
	Subject  string    `json:"subject,omitempty"`
	User     string    `json:"user,omitempty"`
	Type     string    `json:"type,omitempty"`
	Contains string    `json:"contains,omitempty"`
	Since    time.Time `json:"since,omitzero"`
	Until    time.Time `json:"until,omitzero"`
	Limit    int       `json:"limit,omitempty"`
}

// PublishRequest is the input to Publish for test or operator events.
type PublishRequest struct {
	Subject   string          `json:"subject"`
	Source    string          `json:"source,omitempty"`
	Type      string          `json:"type,omitempty"`
	SubjectID string          `json:"subject_id,omitempty"`
	User      string          `json:"user,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}

// PublishResult is the confirmation returned by Publish.
type PublishResult struct {
	ID       string `json:"id"`
	Subject  string `json:"subject"`
	Stream   string `json:"stream"`
	Sequence uint64 `json:"sequence"`
	Event    Event  `json:"event"`
}

// Overview returns the bus URL, running state, and all streams.
func (s *Service) Overview(ctx context.Context) (Overview, error) {
	streams, err := s.Streams(ctx)
	if err != nil {
		return Overview{}, err
	}
	return Overview{
		URL:     s.url,
		Running: !s.isClosed() && s.nc.IsConnected(),
		Streams: streams,
	}, nil
}

func (s *Service) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Streams lists every JetStream stream on the Outpost bus.
func (s *Service) Streams(ctx context.Context) ([]StreamInfo, error) {
	lister := s.js.ListStreams(ctx)
	var out []StreamInfo
	for info := range lister.Info() {
		out = append(out, StreamInfo{
			Name:        info.Config.Name,
			Description: info.Config.Description,
			Subjects:    append([]string(nil), info.Config.Subjects...),
			Messages:    info.State.Msgs,
			Bytes:       info.State.Bytes,
			FirstSeq:    info.State.FirstSeq,
			LastSeq:     info.State.LastSeq,
			FirstTime:   info.State.FirstTime,
			LastTime:    info.State.LastTime,
			Consumers:   info.State.Consumers,
			MaxAge:      info.Config.MaxAge,
		})
	}
	if err := lister.Err(); err != nil {
		return nil, fmt.Errorf("bus: list streams: %w", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Consumers lists consumers and their lag for stream (default OUTPOST).
func (s *Service) Consumers(ctx context.Context, streamName string) ([]ConsumerInfo, error) {
	if streamName == "" {
		streamName = StreamEvents
	}
	stream, err := s.js.Stream(ctx, streamName)
	if err != nil {
		return nil, fmt.Errorf("bus: open stream %s: %w", streamName, err)
	}
	lister := stream.ListConsumers(ctx)
	var out []ConsumerInfo
	for ci := range lister.Info() {
		// Every consumer Outpost keeps for an app or for itself is durable;
		// one without a durable name is a live tail's ephemeral reader, gone
		// shortly after it stops, and isn't a subscription.
		if ci.Config.Durable == "" {
			continue
		}
		app, filter := parseConsumerDescription(ci.Config.Description)
		if filter == "" {
			filter = ci.Config.FilterSubject
		}
		if app == "" {
			app, _, _ = strings.Cut(ci.Name, "-")
		}
		out = append(out, ConsumerInfo{
			Stream:         ci.Stream,
			Name:           ci.Name,
			App:            app,
			FilterSubject:  filter,
			Delivered:      ci.Delivered.Stream,
			AckFloor:       ci.AckFloor.Stream,
			NumAckPending:  ci.NumAckPending,
			NumPending:     ci.NumPending,
			NumRedelivered: ci.NumRedelivered,
			NumWaiting:     ci.NumWaiting,
			MaxDeliver:     ci.Config.MaxDeliver,
			Created:        ci.Created,
		})
	}
	if err := lister.Err(); err != nil {
		return nil, fmt.Errorf("bus: list consumers: %w", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// scanBudget is how long one browse may read for. Events and dead letters
// are read one at a time, newest first, so a filter that rarely matches on
// a full stream could otherwise read until its caller gave up and show
// nothing at all.
const scanBudget = 5 * time.Second

// scanNow is the clock browses are timed by; tests replace it.
var scanNow = time.Now

// PartialError comes with the results of a browse that ran out of time
// before reaching the oldest message: they are every match from the newest
// back to sequence Through, and nothing older was read.
type PartialError struct {
	Stream  string `json:"stream"`
	Through uint64 `json:"through"`
}

func (e *PartialError) Error() string {
	return fmt.Sprintf("searched %s back to #%d before time ran out; older messages weren't searched", e.Stream, e.Through)
}

// scanUntil is when a browse under ctx stops reading: after scanBudget, or
// sooner if ctx ends first, leaving time to send what was found.
func scanUntil(ctx context.Context) time.Time {
	now := scanNow()
	stop := now.Add(scanBudget)
	if dl, ok := ctx.Deadline(); ok {
		if early := dl.Add(-dl.Sub(now) / 5); early.Before(stop) {
			stop = early
		}
	}
	return stop
}

// Events browses and searches stored events in a stream (default OUTPOST),
// returning newest matching events first. If it runs out of time first it
// returns what it found with a *PartialError.
func (s *Service) Events(ctx context.Context, q EventQuery) ([]EventRecord, error) {
	streamName := q.Stream
	if streamName == "" {
		streamName = StreamEvents
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}

	stream, err := s.js.Stream(ctx, streamName)
	if err != nil {
		return nil, fmt.Errorf("bus: open stream %s: %w", streamName, err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		return nil, fmt.Errorf("bus: stream %s info: %w", streamName, err)
	}
	if info.State.Msgs == 0 || info.State.LastSeq == 0 {
		return []EventRecord{}, nil
	}

	containsLower := strings.ToLower(strings.TrimSpace(q.Contains))
	results := make([]EventRecord, 0, min(limit, int(info.State.Msgs)))

	stop := scanUntil(ctx)
	for seq := info.State.LastSeq; seq >= info.State.FirstSeq && len(results) < limit; seq-- {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if scanNow().After(stop) {
			return results, &PartialError{Stream: streamName, Through: seq + 1}
		}
		raw, err := stream.GetMsg(ctx, seq)
		if err != nil {
			if errors.Is(err, jetstream.ErrMsgNotFound) {
				if seq == 0 {
					break
				}
				continue
			}
			return nil, err
		}
		if !q.Since.IsZero() && raw.Time.Before(q.Since) {
			// Stream sequences are monotonically ordered by time, so older
			// sequences won't match Since either.
			break
		}
		if !q.Until.IsZero() && raw.Time.After(q.Until) {
			if seq == 0 {
				break
			}
			continue
		}
		if q.Subject != "" && !MatchSubject(q.Subject, raw.Subject) {
			if seq == 0 {
				break
			}
			continue
		}

		rec := decodeEventRecord(streamName, raw.Sequence, raw.Subject, raw.Time, raw.Data)
		rec.ReplayedFrom = s.auth.replayedFrom(raw.Subject, raw.Header)
		if q.User != "" && rec.Event.OutpostUser != q.User {
			if seq == 0 {
				break
			}
			continue
		}
		if q.Type != "" && rec.Event.Type != q.Type {
			if seq == 0 {
				break
			}
			continue
		}
		if containsLower != "" && !strings.Contains(strings.ToLower(string(raw.Data)), containsLower) &&
			!strings.Contains(strings.ToLower(raw.Subject), containsLower) {
			if seq == 0 {
				break
			}
			continue
		}
		results = append(results, rec)
		if seq == 0 {
			break
		}
	}
	return results, nil
}

// Tail streams live events matching subject (default "outpost.>") to fn until
// ctx ends or fn returns a non-nil error.
func (s *Service) Tail(ctx context.Context, subject string, fn func(EventRecord) error) error {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = "outpost.>"
	}
	if err := ValidatePattern(subject); err != nil {
		return err
	}

	// Read from the stream when it can, so each record carries its stream
	// sequence and publish time like the ones Events returns; an ordered
	// consumer is ephemeral and the server drops it once the tail ends.
	if s.js != nil {
		// From the moment Tail was asked, not from when the consumer exists,
		// so nothing published in between is missed.
		from := time.Now()
		cons, err := s.js.OrderedConsumer(ctx, StreamEvents, jetstream.OrderedConsumerConfig{
			FilterSubjects:    []string{subject},
			DeliverPolicy:     jetstream.DeliverByStartTimePolicy,
			OptStartTime:      &from,
			InactiveThreshold: 30 * time.Second,
		})
		if err == nil {
			return s.tailOrdered(ctx, cons, fn)
		}
		s.logf("bus: tail %s from the stream: %v; following live messages without sequence numbers", subject, err)
	}

	ch := make(chan *nats.Msg, 128)
	sub, err := s.nc.ChanSubscribe(subject, ch)
	if err != nil {
		return fmt.Errorf("bus: subscribe %s: %w", subject, err)
	}
	defer func() {
		_ = sub.Unsubscribe() // ending tail
	}()
	if err := s.nc.Flush(); err != nil {
		return fmt.Errorf("bus: flush tail: %w", err)
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case m, ok := <-ch:
			if !ok {
				return nil
			}
			rec := decodeEventRecord(StreamEvents, 0, m.Subject, time.Now().UTC(), m.Data)
			rec.ReplayedFrom = s.auth.replayedFrom(m.Subject, m.Header)
			if err := fn(rec); err != nil {
				return err
			}
		}
	}
}

// tailOrdered hands fn each new message from cons until ctx ends or fn
// fails.
func (s *Service) tailOrdered(ctx context.Context, cons jetstream.Consumer, fn func(EventRecord) error) error {
	it, err := cons.Messages()
	if err != nil {
		return fmt.Errorf("bus: tail: %w", err)
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		// Next blocks; stopping the iterator is what ends it on cancel.
		select {
		case <-ctx.Done():
		case <-done:
		}
		it.Stop()
	}()
	for {
		m, err := it.Next()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, jetstream.ErrMsgIteratorClosed) {
				return nil
			}
			return fmt.Errorf("bus: tail: %w", err)
		}
		var seq uint64
		at := time.Now().UTC()
		if md, err := m.Metadata(); err == nil {
			seq, at = md.Sequence.Stream, md.Timestamp.UTC()
		}
		rec := decodeEventRecord(StreamEvents, seq, m.Subject(), at, m.Data())
		rec.ReplayedFrom = s.auth.replayedFrom(m.Subject(), m.Headers())
		if err := fn(rec); err != nil {
			return err
		}
	}
}

// Publish publishes a CloudEvents 1.0 event to the bus on behalf of an operator
// or test tool, filling standard CloudEvents defaults where omitted.
func (s *Service) Publish(ctx context.Context, req PublishRequest) (PublishResult, error) {
	req.Subject = strings.TrimSpace(req.Subject)
	if err := ValidateSubject(req.Subject); err != nil {
		return PublishResult{}, err
	}
	app := AppOwner(req.Subject)
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "outpost/" + app
	}
	evType := strings.TrimSpace(req.Type)
	if evType == "" {
		evType = req.Subject + ".v1"
	}
	data := req.Data
	if len(data) == 0 {
		data = json.RawMessage(`{}`)
	} else if !json.Valid(data) {
		return PublishResult{}, errors.New("data must be valid JSON")
	}

	ev := Event{
		SpecVersion:     CloudEventsSpecVersion,
		ID:              uuid.NewString(),
		Source:          source,
		Type:            evType,
		Time:            time.Now().UTC(),
		Subject:         strings.TrimSpace(req.SubjectID),
		DataContentType: "application/json",
		Data:            data,
		OutpostUser:     strings.TrimSpace(req.User),
	}
	if err := ev.Validate(); err != nil {
		return PublishResult{}, err
	}
	body, err := json.Marshal(ev)
	if err != nil {
		return PublishResult{}, fmt.Errorf("marshal event: %w", err)
	}
	ack, err := s.js.Publish(ctx, req.Subject, body, jetstream.WithMsgID(ev.ID))
	if err != nil {
		return PublishResult{}, fmt.Errorf("publish %s: %w", req.Subject, err)
	}
	return PublishResult{
		ID:       ev.ID,
		Subject:  req.Subject,
		Stream:   ack.Stream,
		Sequence: ack.Sequence,
		Event:    ev,
	}, nil
}

func decodeEventRecord(stream string, seq uint64, subject string, publishedAt time.Time, data []byte) EventRecord {
	rec := EventRecord{
		Stream:      stream,
		Sequence:    seq,
		Subject:     subject,
		PublishedAt: publishedAt,
	}
	var ev Event
	if err := json.Unmarshal(data, &ev); err == nil && ev.ID != "" {
		rec.Event = ev
	} else {
		rec.Raw = string(data)
	}
	return rec
}
