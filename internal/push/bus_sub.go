package push

import (
	"context"
	"encoding/json"
	"errors"
	"time"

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

// busStopWait bounds how long RunBus waits for an in-flight delivery on the
// way out.
const busStopWait = 5 * time.Second

// busRetryDelay is how long a notification that can't be sent yet (the
// gateway isn't up, or the app is over its hourly limit) waits before it is
// redelivered. An immediate nak would spend every delivery attempt within
// milliseconds and dead-letter it, as happened to a backlog consumed before
// the gateway had started.
var busRetryDelay = time.Minute

// ReserveBus creates the push service's consumer on b ahead of RunBus. The
// daemon calls it before the first apply: an app's consumer name is its name
// and subject joined with '-', so an app called "outpost" subscribing to
// outpost.push.notifications would otherwise claim this name first, and
// notifications sent over the bus would go nowhere.
func (s *Service) ReserveBus(ctx context.Context, b *bus.Service) error {
	if b == nil {
		return nil
	}
	_, err := b.EnsureInternalConsumer(ctx, "push", BusConsumer, BusSubject)
	return err
}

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
	<-ctx.Done()
	// Stop alone doesn't wait for a handler already running, and push.db is
	// closed once this returns, so wait for consuming to finish, but not
	// forever on a broker that has gone away.
	cc.Stop()
	select {
	case <-cc.Closed():
	case <-time.After(busStopWait):
	}
	return nil
}

func (s *Service) handleBusMsg(m jetstream.Msg) {
	var ev bus.Event
	if err := json.Unmarshal(m.Data(), &ev); err != nil || ev.ID == "" {
		s.logf("push: bus event on %s is not a valid CloudEvent; dead-lettering via nak", m.Subject())
		_ = m.Nak() // retries until DLQ so operators can inspect malformed events
		return
	}
	app := bus.AppOwner(m.Subject())
	if app == "" {
		s.logf("push: bus event %s on %s has no app owner", ev.ID, m.Subject())
		_ = m.Nak()
		return
	}
	// An event's id is whatever its publisher wrote, so on its own it would
	// let one app, having seen another's id, spend it first and have the
	// other's notification dropped as a duplicate. The subject's app is the
	// one thing NATS vouches for, so ids are only compared within it.
	seenKey := app + "/" + ev.ID
	seen, err := s.store.hasSeenEvent(seenKey)
	if err != nil {
		s.logf("push: check seen event %s: %v", ev.ID, err)
		_ = m.Nak() // transient sqlite error
		return
	}
	if seen {
		_ = m.Ack() // duplicate delivery
		return
	}

	var req sendRequest
	if err := json.Unmarshal(ev.Data, &req); err != nil {
		s.logf("push: bus event %s from %s has invalid notification data: %v", ev.ID, app, err)
		_ = m.Nak()
		return
	}
	to := req.To
	if len(to) > maxRecipients {
		// The same bound POST /v1/send holds an app to.
		s.logf("push: bus event %s from %s names %d recipients, more than %d", ev.ID, app, len(to), maxRecipients)
		_ = m.Nak() // like other bad data: retried until it dead-letters, where an operator can see it
		return
	}
	if len(to) == 0 && ev.OutpostUser != "" {
		to = []string{ev.OutpostUser}
	}

	if _, err := s.Send(app, to, req.Notification); err != nil {
		if errors.Is(err, ErrNotReady) || errors.Is(err, ErrLimit) {
			s.logf("push: bus event %s from %s deferred: %v", ev.ID, app, err)
			_ = m.NakWithDelay(busRetryDelay) // redelivered later; a failed nak is redelivered after AckWait anyway
			return
		}
		s.logf("push: bus event %s from %s failed: %v", ev.ID, app, err)
		_ = m.Nak()
		return
	}

	if err := s.store.markEventSeen(seenKey); err != nil {
		s.logf("push: record seen event %s: %v", ev.ID, err)
	}
	_ = m.Ack() // side effect committed
}
