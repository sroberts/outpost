package push

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/sroberts/outpost/internal/bus"
)

// Bus notification subscription constants. Apps publish CloudEvents under
// outpost.<app>.notification.<action> (for example outpost.domestique.notification.created),
// and the shared push service subscribes to deliver them.
const (
	BusSubject  = "outpost.*.notification.>"
	BusConsumer = "outpost-push-notifications"
)

// RunBus subscribes the push service to notification events on b until ctx
// ends. Delivery is at-least-once and deduplicated on CloudEvents id in push.db.
func (s *Service) RunBus(ctx context.Context, b *bus.Service) error {
	if b == nil {
		return nil
	}
	cons, err := b.EnsureInternalConsumer(ctx, "push", BusConsumer, BusSubject)
	if err != nil {
		return err
	}
	cc, err := cons.Consume(func(m jetstream.Msg) {
		s.handleBusMsg(m)
	})
	if err != nil {
		return err
	}
	defer cc.Stop()
	<-ctx.Done()
	return nil
}

func (s *Service) handleBusMsg(m jetstream.Msg) {
	var ev bus.Event
	if err := json.Unmarshal(m.Data(), &ev); err != nil || ev.ID == "" {
		s.logf("push: bus event on %s is not a valid CloudEvent; dead-lettering via nak", m.Subject())
		_ = m.Nak() // retries until DLQ so operators can inspect malformed events
		return
	}
	seen, err := s.store.hasSeenEvent(ev.ID)
	if err != nil {
		s.logf("push: check seen event %s: %v", ev.ID, err)
		_ = m.Nak() // transient sqlite error
		return
	}
	if seen {
		_ = m.Ack() // duplicate delivery
		return
	}

	app := bus.AppOwner(m.Subject())
	if app == "" {
		s.logf("push: bus event %s on %s has no app owner", ev.ID, m.Subject())
		_ = m.Nak()
		return
	}

	var req sendRequest
	if err := json.Unmarshal(ev.Data, &req); err != nil {
		s.logf("push: bus event %s from %s has invalid notification data: %v", ev.ID, app, err)
		_ = m.Nak()
		return
	}
	to := req.To
	if len(to) == 0 && ev.OutpostUser != "" {
		to = []string{ev.OutpostUser}
	}

	if _, err := s.Send(app, to, req.Notification); err != nil {
		if errors.Is(err, ErrNotReady) || errors.Is(err, ErrLimit) {
			s.logf("push: bus event %s from %s deferred: %v", ev.ID, app, err)
		} else {
			s.logf("push: bus event %s from %s failed: %v", ev.ID, app, err)
		}
		_ = m.Nak()
		return
	}

	if err := s.store.markEventSeen(ev.ID); err != nil {
		s.logf("push: record seen event %s: %v", ev.ID, err)
	}
	_ = m.Ack() // side effect committed
}
