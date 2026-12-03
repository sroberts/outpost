package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

const (
	hdrDLQID              = "Outpost-DLQ-ID"
	hdrDLQApp             = "Outpost-DLQ-App"
	hdrDLQConsumer        = "Outpost-DLQ-Consumer"
	hdrDLQOriginalSubject = "Outpost-DLQ-Original-Subject"
	hdrDLQOriginalSeq     = "Outpost-DLQ-Original-Seq"
	hdrDLQDeliveries      = "Outpost-DLQ-Deliveries"
	hdrDLQFailedAt        = "Outpost-DLQ-Failed-At"
	hdrReplayedFromDLQ    = "Outpost-Replayed-From-DLQ"
)

type maxDeliverAdvisory struct {
	Stream     string `json:"stream"`
	Consumer   string `json:"consumer"`
	StreamSeq  uint64 `json:"stream_seq"`
	Deliveries uint64 `json:"deliveries"`
}

// DLQEntry is one dead-lettered event stored in OUTPOST_DLQ under outpost.dlq.<app>.
type DLQEntry struct {
	ID              string    `json:"id"`
	Sequence        uint64    `json:"sequence"`
	App             string    `json:"app"`
	Consumer        string    `json:"consumer"`
	OriginalSubject string    `json:"original_subject"`
	OriginalSeq     uint64    `json:"original_seq"`
	Deliveries      uint64    `json:"deliveries"`
	FailedAt        time.Time `json:"failed_at"`
	Event           Event     `json:"event"`
	Raw             string    `json:"raw,omitempty"`
}

// ReplayResult describes a replayed dead-letter entry.
type ReplayResult struct {
	DLQID    string `json:"dlq_id"`
	EventID  string `json:"event_id"`
	App      string `json:"app"`
	Subject  string `json:"subject"`
	Sequence uint64 `json:"sequence"`
}

func (s *Service) startDLQRouter() error {
	ctx, cancel := context.WithCancel(context.Background())
	s.dlqStop = cancel

	advisories := make(chan maxDeliverAdvisory, 256)
	sub, err := s.nc.Subscribe("$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES."+StreamEvents+".*", func(m *nats.Msg) {
		var adv maxDeliverAdvisory
		if err := json.Unmarshal(m.Data, &adv); err != nil {
			s.logf("bus: parse max-deliver advisory: %v", err)
			return
		}
		select {
		case advisories <- adv:
		default:
			s.logf("bus: dlq advisory queue full, dropping advisory for %s seq %d", adv.Consumer, adv.StreamSeq)
		}
	})
	if err != nil {
		cancel()
		return err
	}
	if err := s.nc.Flush(); err != nil {
		_ = sub.Unsubscribe() // failing anyway
		cancel()
		return err
	}
	s.dlqSub = sub

	s.dlqWg.Add(1)
	go func() {
		defer s.dlqWg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case adv := <-advisories:
				s.handleMaxDeliver(ctx, adv)
			}
		}
	}()
	return nil
}

func (s *Service) handleMaxDeliver(ctx context.Context, adv maxDeliverAdvisory) {
	opCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	stream, err := s.js.Stream(opCtx, StreamEvents)
	if err != nil {
		s.logf("bus: dlq fetch stream: %v", err)
		return
	}
	orig, err := stream.GetMsg(opCtx, adv.StreamSeq)
	if err != nil {
		s.logf("bus: dlq fetch seq %d for consumer %s: %v", adv.StreamSeq, adv.Consumer, err)
		return
	}

	app := ""
	if ci, err := s.js.Consumer(opCtx, StreamEvents, adv.Consumer); err == nil {
		if info, err := ci.Info(opCtx); err == nil {
			app, _ = parseConsumerDescription(info.Config.Description)
		}
	}
	if app == "" {
		app, _, _ = strings.Cut(adv.Consumer, "-")
	}
	if app == "" {
		app = "unknown"
	}

	dlqID := uuid.NewString()
	msg := nats.NewMsg("outpost.dlq." + app)
	msg.Data = orig.Data
	msg.Header.Set(hdrDLQID, dlqID)
	msg.Header.Set(hdrDLQApp, app)
	msg.Header.Set(hdrDLQConsumer, adv.Consumer)
	msg.Header.Set(hdrDLQOriginalSubject, orig.Subject)
	msg.Header.Set(hdrDLQOriginalSeq, strconv.FormatUint(adv.StreamSeq, 10))
	msg.Header.Set(hdrDLQDeliveries, strconv.FormatUint(adv.Deliveries, 10))
	msg.Header.Set(hdrDLQFailedAt, time.Now().UTC().Format(time.RFC3339))

	if _, err := s.js.PublishMsg(opCtx, msg); err != nil {
		s.logf("bus: publish dlq for %s (consumer %s seq %d): %v", app, adv.Consumer, adv.StreamSeq, err)
	}
}

// DLQList returns dead-letter entries, optionally filtered to one app, newest
// first. If it runs out of time first it returns what it found with a
// *PartialError.
func (s *Service) DLQList(ctx context.Context, app string, limit int) ([]DLQEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	stream, err := s.js.Stream(ctx, StreamDLQ)
	if err != nil {
		return nil, fmt.Errorf("bus: open dlq stream: %w", err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		return nil, fmt.Errorf("bus: dlq info: %w", err)
	}
	if info.State.Msgs == 0 || info.State.LastSeq == 0 {
		return []DLQEntry{}, nil
	}

	wantSubject := ""
	if app != "" {
		wantSubject = "outpost.dlq." + app
	}

	entries := make([]DLQEntry, 0, min(limit, int(info.State.Msgs)))
	stop := scanUntil(ctx)
	for seq := info.State.LastSeq; seq >= info.State.FirstSeq && len(entries) < limit; seq-- {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if scanNow().After(stop) {
			return entries, &PartialError{Stream: StreamDLQ, Through: seq + 1}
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
		if wantSubject != "" && raw.Subject != wantSubject {
			if seq == 0 {
				break
			}
			continue
		}
		entries = append(entries, decodeDLQEntry(raw))
		if seq == 0 {
			break
		}
	}
	return entries, nil
}

// DLQReplay republishes a dead-letter entry back onto its original subject on
// OUTPOST and removes it from OUTPOST_DLQ. id may be the DLQ entry ID, the
// CloudEvents event ID, or the DLQ stream sequence number.
func (s *Service) DLQReplay(ctx context.Context, id string) (ReplayResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return ReplayResult{}, errors.New("dlq id is required")
	}
	stream, err := s.js.Stream(ctx, StreamDLQ)
	if err != nil {
		return ReplayResult{}, fmt.Errorf("bus: open dlq stream: %w", err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		return ReplayResult{}, fmt.Errorf("bus: dlq info: %w", err)
	}

	var matched *jetstream.RawStreamMsg
	var entry DLQEntry

	// Scan OUTPOST_DLQ newest-first for a matching DLQ ID or event ID. This
	// comes first: an app may number its events, and "12" naming its event
	// mustn't replay whatever sits at sequence 12.
	var searched *PartialError
	if info.State.Msgs > 0 && info.State.LastSeq > 0 {
		stop := scanUntil(ctx)
		for seq := info.State.LastSeq; seq >= info.State.FirstSeq; seq-- {
			if ctx.Err() != nil {
				return ReplayResult{}, ctx.Err()
			}
			if scanNow().After(stop) {
				searched = &PartialError{Stream: StreamDLQ, Through: seq + 1}
				break
			}
			raw, err := stream.GetMsg(ctx, seq)
			if err != nil {
				if errors.Is(err, jetstream.ErrMsgNotFound) {
					if seq == 0 {
						break
					}
					continue
				}
				return ReplayResult{}, err
			}
			cand := decodeDLQEntry(raw)
			if cand.ID == id || cand.Event.ID == id {
				matched = raw
				entry = cand
				break
			}
			if seq == 0 {
				break
			}
		}
	}

	// Only then the dead letter's sequence on OUTPOST_DLQ.
	if seqNum, err := strconv.ParseUint(id, 10, 64); matched == nil && err == nil && seqNum > 0 {
		if raw, err := stream.GetMsg(ctx, seqNum); err == nil {
			matched = raw
			entry = decodeDLQEntry(raw)
		}
	}

	if matched == nil && searched != nil {
		return ReplayResult{}, fmt.Errorf("dead letter %q not found: %w", id, searched)
	}
	if matched == nil {
		return ReplayResult{}, fmt.Errorf("dead letter %q not found", id)
	}
	if entry.OriginalSubject == "" {
		return ReplayResult{}, fmt.Errorf("dead letter %q has no original subject", id)
	}
	// The daemon's own connection may publish anywhere, so what it replays
	// to is held to an app event subject whatever the entry's header says.
	if err := ValidateSubject(entry.OriginalSubject); err != nil {
		return ReplayResult{}, fmt.Errorf("dead letter %q: %w", id, err)
	}

	msg := nats.NewMsg(entry.OriginalSubject)
	msg.Data = matched.Data
	msg.Header.Set(hdrReplayedFromDLQ, entry.ID)
	// Use a fresh Nats-Msg-Id so JetStream's publish dedupe window never drops
	// an intentional replay; consumers dedupe on the CloudEvents id.
	msg.Header.Set(jetstream.MsgIDHeader, "replay-"+uuid.NewString())

	ack, err := s.js.PublishMsg(ctx, msg)
	if err != nil {
		return ReplayResult{}, fmt.Errorf("replay to %s: %w", entry.OriginalSubject, err)
	}
	if err := stream.DeleteMsg(ctx, matched.Sequence); err != nil && !errors.Is(err, jetstream.ErrMsgNotFound) {
		s.logf("bus: delete replayed dlq seq %d: %v", matched.Sequence, err)
	}
	return ReplayResult{
		DLQID:    entry.ID,
		EventID:  entry.Event.ID,
		App:      entry.App,
		Subject:  entry.OriginalSubject,
		Sequence: ack.Sequence,
	}, nil
}

func decodeDLQEntry(raw *jetstream.RawStreamMsg) DLQEntry {
	hdr := raw.Header
	entry := DLQEntry{
		ID:              hdr.Get(hdrDLQID),
		Sequence:        raw.Sequence,
		App:             hdr.Get(hdrDLQApp),
		Consumer:        hdr.Get(hdrDLQConsumer),
		OriginalSubject: hdr.Get(hdrDLQOriginalSubject),
		FailedAt:        raw.Time,
	}
	if entry.ID == "" {
		entry.ID = strconv.FormatUint(raw.Sequence, 10)
	}
	if entry.App == "" {
		entry.App = strings.TrimPrefix(raw.Subject, "outpost.dlq.")
	}
	if v, err := strconv.ParseUint(hdr.Get(hdrDLQOriginalSeq), 10, 64); err == nil {
		entry.OriginalSeq = v
	}
	if v, err := strconv.ParseUint(hdr.Get(hdrDLQDeliveries), 10, 64); err == nil {
		entry.Deliveries = v
	}
	if ts := hdr.Get(hdrDLQFailedAt); ts != "" {
		if parsed, err := time.Parse(time.RFC3339, ts); err == nil {
			entry.FailedAt = parsed
		}
	}
	var ev Event
	if err := json.Unmarshal(raw.Data, &ev); err == nil && ev.ID != "" {
		entry.Event = ev
	} else {
		entry.Raw = string(raw.Data)
	}
	return entry
}
