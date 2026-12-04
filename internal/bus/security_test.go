package bus

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

func connectApp(t *testing.T, b *Service, app string) *nats.Conn {
	t.Helper()
	env, _ := b.Resolve(app)
	if env == nil {
		t.Fatalf("no bus env for %s", app)
	}
	nc, err := nats.Connect(env[EnvURL], nats.UserCredentials(env[EnvCreds]))
	if err != nil {
		t.Fatalf("connect %s: %v", app, err)
	}
	t.Cleanup(nc.Close)
	return nc
}

func eventsOn(t *testing.T, b *Service, subject string) []EventRecord {
	t.Helper()
	evs, err := b.Events(context.Background(), EventQuery{Subject: subject, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

// A request's reply subject is the client's to choose, and within one account
// JetStream's answer to it is stored like any publish. An app must not be able
// to point that answer at another app's subjects, or at the dead-letter queue.
func TestSecurity_ReplySubjectCannotForgeAnotherAppsEvents(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	own := "outpost.evil.notification.created"
	if err := b.SyncApps(ctx, []AppDecl{
		{Name: "evil", Subscribes: []string{own}},
		{Name: "victim"},
	}); err != nil {
		t.Fatal(err)
	}
	nc := connectApp(t, b, "evil")
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}

	forged := []byte(`{"specversion":"1.0","id":"forged-1","source":"outpost/victim","type":"t","data":{"title":"pwned"}}`)
	// Something the app wrote itself sits in its own consumer...
	if _, err := js.Publish(ctx, own, forged); err != nil {
		t.Fatal(err)
	}
	// ...and is pulled with a reply naming the victim's subject and the DLQ.
	next := "$JS.API.CONSUMER.MSG.NEXT." + StreamEvents + "." + ConsumerName("evil", own)
	_ = nc.PublishRequest(next, "outpost.victim.notification.created", []byte(`{"batch":1}`))
	_ = nc.PublishRequest(next, "outpost.dlq.victim", []byte(`{"batch":1}`))
	// A PubAck aimed the same way.
	_ = nc.PublishRequest(own, "outpost.victim.order.created", forged)
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)

	if evs := eventsOn(t, b, "outpost.victim.>"); len(evs) != 0 {
		t.Fatalf("evil wrote %d events under outpost.victim: %+v", len(evs), evs)
	}
	dlq, err := b.DLQList(ctx, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(dlq) != 0 {
		t.Fatalf("evil wrote %d dead letters: %+v", len(dlq), dlq)
	}
}

// Replies to one app's requests, pulled events included, must not be readable
// by another app listening on _INBOX.>.
func TestSecurity_InboxRepliesStayWithTheirApp(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{
		{Name: "evil"},
		{Name: "victim", Subscribes: []string{"outpost.shop.order.created"}},
	}); err != nil {
		t.Fatal(err)
	}
	evil := connectApp(t, b, "evil")
	snoop, err := evil.SubscribeSync("_INBOX.>")
	if err != nil {
		t.Fatal(err)
	}
	if err := evil.Flush(); err != nil {
		t.Fatal(err)
	}

	if _, err := b.Publish(ctx, PublishRequest{Subject: "outpost.shop.order.created", Data: json.RawMessage(`{"secret":1}`)}); err != nil {
		t.Fatal(err)
	}
	vjs, err := jetstream.New(connectApp(t, b, "victim"))
	if err != nil {
		t.Fatal(err)
	}
	cons, err := vjs.Consumer(ctx, StreamEvents, ConsumerName("victim", "outpost.shop.order.created"))
	if err != nil {
		t.Fatal(err)
	}
	batch, err := cons.Fetch(1, jetstream.FetchMaxWait(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for m := range batch.Messages() {
		n++
		_ = m.Ack()
	}
	if n != 1 {
		t.Fatalf("victim pulled %d events, want 1", n)
	}
	if m, err := snoop.NextMsg(300 * time.Millisecond); err == nil {
		t.Fatalf("evil read victim's reply on %s: %s", m.Subject, m.Data)
	}
}

// A declared wildcard that happens to cover outpost.dlq.* still gets the
// app's live events, but not other apps' dead letters.
func TestSecurity_WildcardSubscriberGetsEventsNotDeadLetters(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{{Name: "watcher", Subscribes: []string{"outpost.*.>"}}}); err != nil {
		t.Fatal(err)
	}
	nc := connectApp(t, b, "watcher")
	sub, err := nc.SubscribeSync("outpost.*.>")
	if err != nil {
		t.Fatal(err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := b.nc.Publish("outpost.dlq.victim", []byte(`dead`)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Publish(ctx, PublishRequest{Subject: "outpost.shop.order.created"}); err != nil {
		t.Fatal(err)
	}
	m, err := sub.NextMsg(2 * time.Second)
	if err != nil {
		t.Fatalf("no live event: %v", err)
	}
	if m.Subject != "outpost.shop.order.created" {
		t.Fatalf("watcher received %s", m.Subject)
	}
	if m, err := sub.NextMsg(300 * time.Millisecond); err == nil {
		t.Fatalf("watcher received %s", m.Subject)
	}
}

// "a" subscribing to outpost.b.c.d and "a-b" to outpost.c.d share a consumer
// name; the second must not take it over or be given creds to pull from it.
func TestSecurity_ConsumerNameCollisionRefused(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if ConsumerName("a", "outpost.b.c.d") != ConsumerName("a-b", "outpost.c.d") {
		t.Fatal("test premise: names should collide")
	}
	err := b.SyncApps(ctx, []AppDecl{
		{Name: "a", Subscribes: []string{"outpost.b.c.d"}},
		{Name: "a-b", Subscribes: []string{"outpost.c.d"}},
	})
	if err == nil || !strings.Contains(err.Error(), "already belongs") {
		t.Fatalf("SyncApps = %v, want a collision error", err)
	}
	if _, ok := b.CredsPath("a-b"); ok {
		t.Fatal("a-b was given creds")
	}
	cons, err := b.Consumers(ctx, StreamEvents)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cons {
		if c.Name == ConsumerName("a", "outpost.b.c.d") && (c.App != "a" || c.FilterSubject != "outpost.b.c.d") {
			t.Fatalf("consumer taken over: %+v", c)
		}
	}
	// An internal consumer's name is held the same way.
	if _, err := b.EnsureInternalConsumer(ctx, "push", ConsumerName("a", "outpost.b.c.d"), "outpost.*.notification.>"); err == nil {
		t.Fatal("internal consumer took over an app's")
	}
}

func TestSecurity_AppNamesMustBeSubjectTokens(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	for _, name := range []string{"domestique.workout", "*", ">", "../escape", "a b", "dlq"} {
		if env, _ := b.Resolve(name); env != nil {
			t.Errorf("Resolve(%q) = %v, want no bus", name, env)
		}
		// A service that never asked for the bus is left out quietly (#193);
		// one that asked is refused.
		if err := b.SyncApps(ctx, []AppDecl{{Name: name}}); err != nil {
			t.Errorf("SyncApps(%q) without [bus] = %v, want it left out quietly", name, err)
		}
		if err := b.SyncApps(ctx, []AppDecl{{Name: name, Subscribes: []string{"outpost.x.y.z"}}}); err == nil {
			t.Errorf("SyncApps(%q) with a subscription succeeded", name)
		}
		if env, _ := b.Resolve(name); env != nil {
			t.Errorf("Resolve(%q) after SyncApps = %v, want no bus", name, env)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(b.dataDir, "creds")); err != nil || len(entries) != 0 {
		t.Errorf("creds dir = %v, %v; want nothing minted", entries, err)
	}
	if _, err := os.Stat(filepath.Join(b.dataDir, "escape.creds")); err == nil {
		t.Fatal("creds written outside the creds directory")
	}
}

// One bad app doesn't stop a removed app losing its credentials.
func TestSecurity_RemovalRevokesEvenWhenAnotherAppFails(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{{Name: "gone"}}); err != nil {
		t.Fatal(err)
	}
	env, _ := b.Resolve("gone")
	creds, err := os.ReadFile(env[EnvCreds])
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(t.TempDir(), "copy.creds")
	if err := os.WriteFile(copyPath, creds, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.SyncApps(ctx, []AppDecl{{Name: "bad.name", Subscribes: []string{"outpost.x.y.z"}}}); err == nil {
		t.Fatal("want an error for bad.name")
	}
	if nc, err := nats.Connect(b.URL(), nats.UserCredentials(copyPath)); err == nil {
		nc.Close()
		t.Fatal("removed app's creds still connect")
	}
}

// Changing an app's subscriptions revokes the creds it had.
func TestSecurity_ManifestChangeRevokesOldCreds(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{{Name: "app", Subscribes: []string{"outpost.x.y.z"}}}); err != nil {
		t.Fatal(err)
	}
	env, _ := b.Resolve("app")
	old, err := os.ReadFile(env[EnvCreds])
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(t.TempDir(), "old.creds")
	if err := os.WriteFile(copyPath, old, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := b.SyncApps(ctx, []AppDecl{{Name: "app"}}); err != nil {
		t.Fatal(err)
	}
	if nc, err := nats.Connect(b.URL(), nats.UserCredentials(copyPath)); err == nil {
		nc.Close()
		t.Fatal("old creds still connect after the manifest changed")
	}
	// The new ones do.
	connectApp(t, b, "app")
}

// Revocations live in memory, so a restart must not bring back creds minted
// before it.
func TestSecurity_RestartInvalidatesEarlierCreds(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	first, err := Open(Options{DataDir: dir, Listen: "127.0.0.1:0", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.SyncApps(ctx, []AppDecl{{Name: "app", Subscribes: []string{"outpost.x.y.z"}}}); err != nil {
		t.Fatal(err)
	}
	env, _ := first.Resolve("app")
	old, err := os.ReadFile(env[EnvCreds])
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(t.TempDir(), "old.creds")
	if err := os.WriteFile(copyPath, old, 0o600); err != nil {
		t.Fatal(err)
	}

	second := openTestBus(t, func(o *Options) { o.DataDir = dir })
	if nc, err := nats.Connect(second.URL(), nats.UserCredentials(copyPath)); err == nil {
		nc.Close()
		t.Fatal("creds from before the restart still connect")
	}
	// The file an app still running from before reads on reconnect is
	// already new, with the same subscriptions, before any apply.
	nc, err := nats.Connect(second.URL(), nats.UserCredentials(env[EnvCreds]))
	if err != nil {
		t.Fatalf("reminted creds: %v", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.Consumer(ctx, StreamEvents, ConsumerName("app", "outpost.x.y.z")); err != nil {
		t.Fatalf("reminted creds lost their consumer: %v", err)
	}
}

func TestSecurity_ReplayOnlyToAppSubjects(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	msg := nats.NewMsg("outpost.dlq.app")
	msg.Data = []byte(`{}`)
	msg.Header.Set(hdrDLQID, "bad-1")
	msg.Header.Set(hdrDLQOriginalSubject, "$JS.API.STREAM.DELETE."+StreamEvents)
	if _, err := b.js.PublishMsg(ctx, msg); err != nil {
		t.Fatal(err)
	}
	if _, err := b.DLQReplay(ctx, "bad-1"); err == nil {
		t.Fatal("replayed to a JetStream API subject")
	}
	if _, err := b.js.Stream(ctx, StreamEvents); err != nil {
		t.Fatalf("events stream: %v", err)
	}
}

func TestSecurity_StreamsAreSizeCapped(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	for name, want := range map[string]int64{StreamEvents: maxEventsBytes, StreamDLQ: maxDLQBytes} {
		st, err := b.js.Stream(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		if got := st.CachedInfo().Config.MaxBytes; got != want {
			t.Errorf("%s MaxBytes = %d, want %d", name, got, want)
		}
	}
}

func TestValidatePattern(t *testing.T) {
	for _, ok := range []string{"outpost.>", "outpost.*.notification.>", "outpost.a.b.c"} {
		if err := ValidatePattern(ok); err != nil {
			t.Errorf("ValidatePattern(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", ">", "$SYS.>", "outpost", "outpost.>.x", "outpost.a b", "outpost..x", "outpost.a>"} {
		if err := ValidatePattern(bad); err == nil {
			t.Errorf("ValidatePattern(%q) succeeded", bad)
		}
	}
}

// A connection made with creds that are then revoked doesn't keep working.
func TestSecurity_RevocationClosesOpenConnections(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{{Name: "app", Subscribes: []string{"outpost.x.y.z"}}}); err != nil {
		t.Fatal(err)
	}
	nc := connectApp(t, b, "app")
	if err := b.SyncApps(ctx, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for nc.IsConnected() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if nc.IsConnected() {
		if err := nc.Publish("outpost.app.a.b", []byte(`{}`)); err == nil {
			_ = nc.Flush()
		}
		if evs := eventsOn(t, b, "outpost.app.>"); len(evs) != 0 {
			t.Fatalf("revoked connection still published: %+v", evs)
		}
	}
}
