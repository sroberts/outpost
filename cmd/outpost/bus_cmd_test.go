package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/bus"
	"github.com/sroberts/outpost/internal/ipc"
)

func TestBusCLI_StreamsPublishEventsConsumersAndDLQ(t *testing.T) {
	home, err := os.MkdirTemp("", "opbus")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })

	b, err := bus.Open(bus.Options{
		DataDir: filepath.Join(home, "bus"),
		Listen:  "127.0.0.1:0",
		AckWait: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("open bus: %v", err)
	}
	defer b.Close()

	if err := b.SyncApps(context.Background(), []bus.AppDecl{
		{Name: "domestique", Publishes: []string{"workout.moved"}},
		{Name: "span", Subscribes: []string{"outpost.domestique.workout.moved"}},
	}); err != nil {
		t.Fatal(err)
	}

	srv, err := ipc.Listen(filepath.Join(home, "outpost.sock"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv.UseBus(b)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ctx) }()
	defer func() {
		cancel()
		_ = srv.Close()
		<-done
	}()

	runCLI := func(args ...string) string {
		t.Helper()
		var out, errBuf bytes.Buffer
		full := append([]string{"--home", home}, args...)
		if err := run(full, &out, &errBuf); err != nil {
			t.Fatalf("outpost %v failed: %v (stderr=%s)", args, err, errBuf.String())
		}
		return out.String()
	}

	streams := runCLI("bus", "streams")
	if !strings.Contains(streams, "OUTPOST") || !strings.Contains(streams, "OUTPOST_DLQ") {
		t.Fatalf("unexpected bus streams output:\n%s", streams)
	}

	pub := runCLI("bus", "publish", "outpost.domestique.workout.moved", "--user", "alice", "--data", `{"day":"tue"}`)
	if !strings.Contains(pub, "published") || !strings.Contains(pub, "outpost.domestique.workout.moved") {
		t.Fatalf("unexpected bus publish output:\n%s", pub)
	}

	evs := runCLI("bus", "events", "outpost.domestique.>", "--user", "alice")
	if !strings.Contains(evs, "outpost.domestique.workout.moved") || !strings.Contains(evs, "alice") {
		t.Fatalf("unexpected bus events output:\n%s", evs)
	}

	cons := runCLI("bus", "consumers")
	if !strings.Contains(cons, "span-domestique-workout-moved") {
		t.Fatalf("unexpected bus consumers output:\n%s", cons)
	}

	dlq := runCLI("bus", "dlq", "list")
	if !strings.Contains(dlq, "No dead letters.") {
		t.Fatalf("unexpected bus dlq list output:\n%s", dlq)
	}
}
