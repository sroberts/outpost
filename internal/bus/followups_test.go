package bus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
)

// The size caps come from Options, reach both streams, and are applied again
// on the next start, so a changed cap doesn't need the streams recreated
// (#191). An event cap past the broker's own 1 MiB raises that too.
func TestBus_SizeCapsFromOptions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	open := func(events, dlq int64, event int32) *Service {
		t.Helper()
		b, err := Open(Options{DataDir: dir, Listen: "127.0.0.1:0", Logf: t.Logf,
			MaxEventsBytes: events, MaxDLQBytes: dlq, MaxEventSize: event})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	caps := func(b *Service) (int64, int64, int32) {
		t.Helper()
		ev, err := b.js.Stream(ctx, StreamEvents)
		if err != nil {
			t.Fatal(err)
		}
		dl, err := b.js.Stream(ctx, StreamDLQ)
		if err != nil {
			t.Fatal(err)
		}
		return ev.CachedInfo().Config.MaxBytes, dl.CachedInfo().Config.MaxBytes, ev.CachedInfo().Config.MaxMsgSize
	}

	b := open(64<<20, 8<<20, 2<<20)
	if e, d, m := caps(b); e != 64<<20 || d != 8<<20 || m != 2<<20 {
		t.Errorf("caps = %d, %d, %d; want 64 MiB, 8 MiB, 2 MiB", e, d, m)
	}
	big := strings.Repeat("x", 1536<<10) // past the broker's default 1 MiB
	if _, err := b.Publish(ctx, PublishRequest{Subject: "outpost.app.thing.done", Data: json.RawMessage(`"` + big + `"`)}); err != nil {
		t.Errorf("a 1.5 MiB event with a 2 MiB cap: %v", err)
	}
	huge := strings.Repeat("x", 2560<<10)
	if _, err := b.Publish(ctx, PublishRequest{Subject: "outpost.app.thing.done", Data: json.RawMessage(`"` + huge + `"`)}); err == nil {
		t.Error("a 2.5 MiB event with a 2 MiB cap was stored")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	// Restarted with the defaults, the same streams take them.
	b = open(0, 0, 0)
	defer func() { _ = b.Close() }()
	if e, d, m := caps(b); e != maxEventsBytes || d != maxDLQBytes || m != maxEventSize {
		t.Errorf("after restart caps = %d, %d, %d; want the defaults", e, d, m)
	}
}

// A service whose name the bus can't use, and that never asked for the bus,
// is left out without an error on every apply (#193).
func TestSyncApps_LeavesOutUnusableNamesQuietly(t *testing.T) {
	var mu sync.Mutex
	var logged []string
	b := openTestBus(t, func(o *Options) {
		o.Logf = func(f string, v ...any) {
			mu.Lock()
			defer mu.Unlock()
			logged = append(logged, fmt.Sprintf(f, v...))
		}
	})
	ctx := context.Background()
	if err := b.SyncApps(ctx, []AppDecl{{Name: "my.app"}, {Name: "dlq"}, {Name: "fine"}}); err != nil {
		t.Fatalf("SyncApps = %v; want the unusable names left out", err)
	}
	if env, _ := b.Resolve("my.app"); env != nil {
		t.Errorf("Resolve(my.app) = %v; want no bus", env)
	}
	if env, _ := b.Resolve("fine"); env == nil {
		t.Error("Resolve(fine) gave no bus")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, l := range logged {
		if strings.Contains(l, "my.app") {
			t.Errorf("logged about my.app: %s", l)
		}
	}
}

// A consumer lookup that fails says nothing about the app, so it keeps its
// creds; only a real name clash takes them away (#193).
func TestEnsureApp_LookupErrorKeepsCreds(t *testing.T) {
	b := openTestBus(t)
	subs := []string{"outpost.other.thing.done"}
	if err := b.SyncApps(context.Background(), []AppDecl{{Name: "app", Subscribes: subs}}); err != nil {
		t.Fatal(err)
	}
	env, rev := b.Resolve("app")

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	// A changed subscription set, so the check runs and its lookup fails.
	if _, _, err := b.EnsureApp(gone, "app", append(subs, "outpost.other.thing.undone")); err == nil {
		t.Fatal("EnsureApp with a cancelled context succeeded")
	}
	if _, err := os.Stat(env[EnvCreds]); err != nil {
		t.Errorf("creds file gone after a failed lookup: %v", err)
	}
	if env2, rev2 := b.Resolve("app"); env2 == nil || rev2 != rev {
		t.Errorf("Resolve after a failed lookup = %v, %q; want the creds it had (%q)", env2, rev2, rev)
	}
}

// A consumer that couldn't be made is tried again when the app next starts,
// not left missing until the next apply (#193).
func TestResolve_RetriesAConsumerThatFailed(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	sub := "outpost.other.thing.done"
	if err := b.SyncApps(ctx, []AppDecl{{Name: "app", Subscribes: []string{sub}}}); err != nil {
		t.Fatal(err)
	}
	cname := ConsumerName("app", sub)
	if err := b.js.DeleteConsumer(ctx, StreamEvents, cname); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.apps["app"].ready = false // as a failed CreateOrUpdateConsumer leaves it
	b.mu.Unlock()

	if env, _ := b.Resolve("app"); env == nil {
		t.Fatal("Resolve gave no bus")
	}
	if _, err := b.js.Consumer(ctx, StreamEvents, cname); err != nil {
		t.Errorf("consumer not made again on Resolve: %v", err)
	}
}

// On start, an app removed while the daemon was down gets no new creds, and
// its old file goes; one still declared gets new ones as before (#193).
func TestOpen_RemintsOnlyDeclaredApps(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b, err := Open(Options{DataDir: dir, Listen: "127.0.0.1:0", Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SyncApps(ctx, []AppDecl{{Name: "kept"}, {Name: "gone"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}

	b, err = Open(Options{DataDir: dir, Listen: "127.0.0.1:0", Logf: t.Logf,
		Declared: func(app string) bool { return app == "kept" }})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	creds := filepath.Join(dir, "creds")
	if _, err := os.Stat(filepath.Join(creds, "gone.creds")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("gone.creds after restart: %v; want removed", err)
	}
	keptCreds := filepath.Join(creds, "kept.creds")
	nc, err := nats.Connect(b.URL(), nats.UserCredentials(keptCreds))
	if err != nil {
		t.Fatalf("kept app's creds don't connect after restart: %v", err)
	}
	nc.Close()
}

// A dead letter is found by its event id before an all-digit id is taken
// for a sequence: an app numbering its events must get the one it named.
func TestDLQReplay_EventIDBeforeSequence(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	// Two dead letters straight onto the DLQ, as the router writes them.
	// The second's event id, "1", is also the first one's sequence.
	for i, evID := range []string{"ev-a", "1"} {
		ev := Event{SpecVersion: "1.0", ID: evID, Source: "outpost/app", Type: "outpost.app.thing.done.v1"}
		data, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		msg := nats.NewMsg("outpost.dlq.app")
		msg.Data = data
		msg.Header.Set(hdrDLQID, fmt.Sprintf("dlq-%d", i))
		msg.Header.Set(hdrDLQApp, "app")
		msg.Header.Set(hdrDLQOriginalSubject, "outpost.app.thing.done")
		if _, err := b.js.PublishMsg(ctx, msg); err != nil {
			t.Fatal(err)
		}
	}
	res, err := b.DLQReplay(ctx, "1")
	if err != nil {
		t.Fatal(err)
	}
	if res.DLQID != "dlq-1" || res.EventID != "1" {
		t.Errorf("replayed %+v; want dlq-1, the one whose event id is 1", res)
	}
	// With no such id, a number is still a sequence.
	res, err = b.DLQReplay(ctx, "1")
	if err != nil {
		t.Fatalf("replay by sequence: %v", err)
	}
	if res.DLQID != "dlq-0" {
		t.Errorf("replayed %+v; want dlq-0, at sequence 1", res)
	}
}

// A browse that runs out of time returns what it found and says how far
// back it got, rather than nothing (#193).
func TestEvents_PartialWhenOutOfTime(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	for i := range 20 {
		if _, err := b.Publish(ctx, PublishRequest{Subject: "outpost.app.thing.done", Data: json.RawMessage(fmt.Sprint(i))}); err != nil {
			t.Fatal(err)
		}
	}

	// Each look at the clock is a second later: the budget runs out after
	// five reads.
	var mu sync.Mutex
	at := time.Now()
	scanNow = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		at = at.Add(time.Second)
		return at
	}
	t.Cleanup(func() { scanNow = time.Now })

	evs, err := b.Events(ctx, EventQuery{Limit: 50})
	var partial *PartialError
	if !errors.As(err, &partial) {
		t.Fatalf("err = %v; want a *PartialError", err)
	}
	if len(evs) == 0 || len(evs) >= 20 {
		t.Fatalf("got %d events; want the newest few", len(evs))
	}
	if oldest := evs[len(evs)-1].Sequence; partial.Through != oldest || evs[0].Sequence != 20 {
		t.Errorf("events #%d..#%d, Through #%d; want newest first down to Through", evs[0].Sequence, oldest, partial.Through)
	}

	dlq, err := b.DLQList(ctx, "", 50)
	if err != nil || len(dlq) != 0 {
		t.Errorf("empty DLQ = %v, %v", dlq, err)
	}
}
