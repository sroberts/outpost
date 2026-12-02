// Package bustest provides an in-process Outpost event bus for app unit and
// integration tests without needing a running Outpost daemon.
package bustest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/sroberts/outpost/internal/bus"
)

// App declares a test app's published and subscribed subjects, matching its
// Outpost manifest's [bus] table.
type App struct {
	Name       string
	Publishes  []string
	Subscribes []string
}

// Bus is a running in-process NATS/JetStream test bus.
type Bus struct {
	svc *bus.Service
}

// Start launches an in-process Outpost event bus backed by t.TempDir() on an
// ephemeral loopback port, provisions credentials and durable consumers for
// apps, and registers cleanup on t.
func Start(t testing.TB, apps ...App) *Bus {
	t.Helper()
	svc, err := bus.Open(bus.Options{
		DataDir:    t.TempDir(),
		Listen:     "127.0.0.1:0",
		Retention:  bus.DefaultRetention,
		MaxDeliver: bus.DefaultMaxDeliver,
		AckWait:    2 * time.Second,
	})
	if err != nil {
		t.Fatalf("bustest.Start: %v", err)
	}
	t.Cleanup(func() {
		if err := svc.Close(); err != nil {
			t.Errorf("bustest close: %v", err)
		}
	})
	decls := make([]bus.AppDecl, len(apps))
	for i, a := range apps {
		decls[i] = bus.AppDecl{Name: a.Name, Publishes: a.Publishes, Subscribes: a.Subscribes}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := svc.SyncApps(ctx, decls); err != nil {
		t.Fatalf("bustest.Start sync apps: %v", err)
	}
	return &Bus{svc: svc}
}

// URL returns the NATS connection URL (OUTPOST_BUS_URL).
func (b *Bus) URL() string { return b.svc.URL() }

// Env returns the environment variables Outpost injects for app:
// OUTPOST_BUS_URL, OUTPOST_BUS_CREDS, and OUTPOST_APP.
func (b *Bus) Env(app string) map[string]string {
	vars, _ := b.svc.Resolve(app)
	return vars
}

// CredsPath returns the path to app's minted NATS credentials file.
func (b *Bus) CredsPath(app string) string {
	vars, _ := b.svc.Resolve(app)
	return vars[bus.EnvCreds]
}

// ConsumerName returns the durable consumer name provisioned for app's
// subscription to filterSubject.
func (b *Bus) ConsumerName(app, filterSubject string) string {
	return bus.ConsumerName(app, filterSubject)
}

// Connect connects to the test bus using app's minted credentials and returns
// both the NATS connection and JetStream context, closing the connection on
// test cleanup.
func (b *Bus) Connect(t testing.TB, app string) (*nats.Conn, jetstream.JetStream) {
	t.Helper()
	env := b.Env(app)
	nc, err := nats.Connect(env[bus.EnvURL], nats.UserCredentials(env[bus.EnvCreds]))
	if err != nil {
		t.Fatalf("bustest.Connect(%s): %v", app, err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatalf("bustest.Connect(%s) jetstream: %v", app, err)
	}
	return nc, js
}

// PublishEvent publishes a CloudEvents 1.0 test event as an operator/test
// fixture and returns the event ID.
func (b *Bus) PublishEvent(ctx context.Context, subject, user, subjectID string, data any) (string, error) {
	var raw json.RawMessage
	if data != nil {
		var err error
		raw, err = json.Marshal(data)
		if err != nil {
			return "", err
		}
	}
	res, err := b.svc.Publish(ctx, bus.PublishRequest{
		Subject:   subject,
		User:      user,
		SubjectID: subjectID,
		Data:      raw,
	})
	if err != nil {
		return "", err
	}
	return res.ID, nil
}

// Events browses events matching subject (empty for all).
func (b *Bus) Events(ctx context.Context, subject string, limit int) ([]bus.EventRecord, error) {
	return b.svc.Events(ctx, bus.EventQuery{Subject: subject, Limit: limit})
}

// DLQ lists dead-lettered events for app (empty for all apps).
func (b *Bus) DLQ(ctx context.Context, app string, limit int) ([]bus.DLQEntry, error) {
	return b.svc.DLQList(ctx, app, limit)
}

// ReplayDLQ replays a dead-lettered event by DLQ ID, event ID, or sequence.
func (b *Bus) ReplayDLQ(ctx context.Context, id string) (bus.ReplayResult, error) {
	return b.svc.DLQReplay(ctx, id)
}
