package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"

	"github.com/sroberts/outpost/internal/bus"
)

// BusService is the part of the embedded event bus the control socket exposes.
// *bus.Service satisfies it.
type BusService interface {
	Overview(ctx context.Context) (bus.Overview, error)
	Events(ctx context.Context, q bus.EventQuery) ([]bus.EventRecord, error)
	Tail(ctx context.Context, subject string, fn func(bus.EventRecord) error) error
	Consumers(ctx context.Context, stream string) ([]bus.ConsumerInfo, error)
	DLQList(ctx context.Context, app string, limit int) ([]bus.DLQEntry, error)
	DLQReplay(ctx context.Context, id string) (bus.ReplayResult, error)
	Publish(ctx context.Context, req bus.PublishRequest) (bus.PublishResult, error)
}

// BusRequest carries arguments for bus.* commands.
type BusRequest struct {
	Stream  string              `json:"stream,omitempty"`
	Subject string              `json:"subject,omitempty"`
	App     string              `json:"app,omitempty"`
	ID      string              `json:"id,omitempty"`
	Limit   int                 `json:"limit,omitempty"`
	Query   *bus.EventQuery     `json:"query,omitempty"`
	Publish *bus.PublishRequest `json:"publish,omitempty"`
}

const (
	busTailReady = "ready"
	busTailEvent = "event"
)

// UseBus enables the bus.* commands on the IPC server. Call before Serve.
func (s *Server) UseBus(b BusService) { s.bus = b }

func (s *Server) dispatchBus(ctx context.Context, req Request) Response {
	if s.bus == nil {
		return errorResponse(errors.New("event bus is not available: this daemon was started without it"))
	}
	br := BusRequest{}
	if req.Bus != nil {
		br = *req.Bus
	}

	switch req.Command {
	case CmdBusStreams:
		ov, err := s.bus.Overview(ctx)
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, BusOverview: &ov}

	case CmdBusEvents:
		q := bus.EventQuery{}
		if br.Query != nil {
			q = *br.Query
		}
		if q.Stream == "" && br.Stream != "" {
			q.Stream = br.Stream
		}
		if q.Subject == "" && br.Subject != "" {
			q.Subject = br.Subject
		}
		if q.Limit == 0 && br.Limit > 0 {
			q.Limit = br.Limit
		}
		evs, err := s.bus.Events(ctx, q)
		var partial *bus.PartialError
		if err != nil && !errors.As(err, &partial) {
			return errorResponse(err)
		}
		return Response{OK: true, BusEvents: evs, BusPartial: partial}

	case CmdBusConsumers:
		cons, err := s.bus.Consumers(ctx, br.Stream)
		if err != nil {
			return errorResponse(err)
		}
		return Response{OK: true, BusConsumers: cons}

	case CmdBusDLQList:
		entries, err := s.bus.DLQList(ctx, br.App, br.Limit)
		var partial *bus.PartialError
		if err != nil && !errors.As(err, &partial) {
			return errorResponse(err)
		}
		return Response{OK: true, BusDLQ: entries, BusPartial: partial}

	case CmdBusDLQReplay:
		res, err := s.bus.DLQReplay(ctx, br.ID)
		if err != nil {
			return errorResponse(err)
		}
		return Response{
			OK:        true,
			BusReplay: &res,
			Message:   fmt.Sprintf("replayed %s to %s (seq %d)", res.DLQID, res.Subject, res.Sequence),
		}

	case CmdBusPublish:
		if br.Publish == nil {
			return errorResponse(errors.New("bus.publish requires publish arguments"))
		}
		res, err := s.bus.Publish(ctx, *br.Publish)
		if err != nil {
			return errorResponse(err)
		}
		return Response{
			OK:         true,
			BusPublish: &res,
			Message:    fmt.Sprintf("published %s to %s (seq %d)", res.ID, res.Subject, res.Sequence),
		}
	}
	return errorResponse(fmt.Errorf("unknown command %q", req.Command))
}

// busTail streams live bus events over conn as newline-delimited JSON frames,
// matching Watch's framing so clients can cancel cleanly or detect disconnects.
func (s *Server) busTail(ctx context.Context, conn net.Conn, req Request) {
	if s.bus == nil {
		writeResponse(conn, errorResponse(errors.New("event bus is not available: this daemon was started without it")))
		return
	}
	subject := ""
	if req.Bus != nil {
		subject = req.Bus.Subject
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-s.closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	_ = conn.SetDeadline(time.Time{})

	var writeMu sync.Mutex
	sendFrame := func(resp Response) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return s.writeFrame(conn, resp)
	}

	// Checked before "ready", so a bad subject is an answer, not a stream
	// that ends at once.
	if subject != "" {
		if err := bus.ValidatePattern(subject); err != nil {
			_ = sendFrame(errorResponse(err))
			return
		}
	}

	if err := sendFrame(Response{OK: true, Message: busTailReady}); err != nil {
		return
	}

	// Periodic heartbeat detects a vanished client on a quiet bus.
	beatDone := make(chan struct{})
	go func() {
		defer close(beatDone)
		t := time.NewTicker(watchHeartbeat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := sendFrame(Response{OK: true, Message: watchHeartbeatMsg}); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	err := s.bus.Tail(ctx, subject, func(rec bus.EventRecord) error {
		r := rec
		if err := sendFrame(Response{OK: true, Message: busTailEvent, BusEvent: &r}); err != nil {
			cancel()
			return err
		}
		return nil
	})
	cancel()
	<-beatDone
	if err != nil && ctx.Err() == nil {
		_ = sendFrame(errorResponse(err))
	}
}

// BusStreams returns the event bus status and streams.
func (c *Client) BusStreams() (bus.Overview, error) {
	resp, err := c.do(Request{Command: CmdBusStreams})
	if err != nil {
		return bus.Overview{}, err
	}
	if resp.BusOverview == nil {
		return bus.Overview{}, errors.New("daemon returned no bus status")
	}
	return *resp.BusOverview, nil
}

// BusEvents browses and searches events matching q. A *bus.PartialError
// comes with the newest matches when the browse ran out of time.
func (c *Client) BusEvents(q bus.EventQuery) ([]bus.EventRecord, error) {
	resp, err := c.do(Request{Command: CmdBusEvents, Bus: &BusRequest{Query: &q}})
	if err != nil {
		return nil, err
	}
	evs := resp.BusEvents
	if evs == nil {
		evs = []bus.EventRecord{}
	}
	if resp.BusPartial != nil {
		return evs, resp.BusPartial
	}
	return evs, nil
}

// BusConsumers lists durable consumers and their lag for stream (empty for OUTPOST).
func (c *Client) BusConsumers(stream string) ([]bus.ConsumerInfo, error) {
	resp, err := c.do(Request{Command: CmdBusConsumers, Bus: &BusRequest{Stream: stream}})
	if err != nil {
		return nil, err
	}
	if resp.BusConsumers == nil {
		return []bus.ConsumerInfo{}, nil
	}
	return resp.BusConsumers, nil
}

// BusDLQList returns dead-letter entries, optionally filtered to app.
func (c *Client) BusDLQList(app string, limit int) ([]bus.DLQEntry, error) {
	resp, err := c.do(Request{Command: CmdBusDLQList, Bus: &BusRequest{App: app, Limit: limit}})
	if err != nil {
		return nil, err
	}
	entries := resp.BusDLQ
	if entries == nil {
		entries = []bus.DLQEntry{}
	}
	if resp.BusPartial != nil {
		return entries, resp.BusPartial
	}
	return entries, nil
}

// BusDLQReplay replays a dead-letter entry by DLQ ID, event ID, or sequence.
func (c *Client) BusDLQReplay(id string) (bus.ReplayResult, error) {
	resp, err := c.do(Request{Command: CmdBusDLQReplay, Bus: &BusRequest{ID: id}})
	if err != nil {
		return bus.ReplayResult{}, err
	}
	if resp.BusReplay == nil {
		return bus.ReplayResult{}, errors.New("daemon returned no replay result")
	}
	return *resp.BusReplay, nil
}

// BusPublish publishes a test CloudEvents 1.0 event to the bus.
func (c *Client) BusPublish(req bus.PublishRequest) (bus.PublishResult, error) {
	resp, err := c.do(Request{Command: CmdBusPublish, Bus: &BusRequest{Publish: &req}})
	if err != nil {
		return bus.PublishResult{}, err
	}
	if resp.BusPublish == nil {
		return bus.PublishResult{}, errors.New("daemon returned no publish result")
	}
	return *resp.BusPublish, nil
}

// BusTail streams live events matching subject until ctx ends or the daemon closes.
func (c *Client) BusTail(ctx context.Context, subject string) (<-chan bus.EventRecord, error) {
	conn, err := net.DialTimeout("unix", c.path, 2*time.Second)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || isConnRefused(err) {
			return nil, ErrNoDaemon
		}
		return nil, fmt.Errorf("connect to %s: %w", c.path, err)
	}
	req := Request{Command: CmdBusTail, Bus: &BusRequest{Subject: subject}}
	body, err := json.Marshal(req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(c.budget(req)))
	if _, err := conn.Write(body); err != nil {
		conn.Close()
		return nil, fmt.Errorf("send request: %w", err)
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}

	dec := json.NewDecoder(conn)
	var first Response
	if err := dec.Decode(&first); err != nil {
		conn.Close()
		return nil, fmt.Errorf("bus tail: read response: %w", err)
	}
	if !first.OK {
		conn.Close()
		return nil, errors.New(first.Error)
	}
	_ = conn.SetDeadline(time.Time{})

	ch := make(chan bus.EventRecord, 64)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	go func() {
		defer close(ch)
		defer conn.Close()
		defer stop()
		for {
			var resp Response
			if err := dec.Decode(&resp); err != nil || !resp.OK || ctx.Err() != nil {
				return
			}
			if resp.Message != busTailEvent || resp.BusEvent == nil {
				continue
			}
			select {
			case ch <- *resp.BusEvent:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}
