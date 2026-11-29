package ai

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

// Serve must not return while a request is still being handled: the daemon
// closes ai.db as soon as it does, and the handler counts usage there.
// http.Server.Serve itself returns the moment Shutdown starts.
func TestServe_WaitsForRequestsInFlight(t *testing.T) {
	h := newHarness(t, "gemma4:e4b", "")
	env, _ := h.svc.Resolve("sous")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.svc.Serve(ctx, ln) }()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"messages":[]}`
	// The headers and half the body: the handler is left reading the rest.
	if _, err := fmt.Fprintf(conn, "POST /openai/v1/chat/completions HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s",
		env[EnvToken], len(body), body[:5]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond) // for the handler to start
	cancel()

	select {
	case err := <-done:
		t.Fatalf("Serve returned (%v) with a request still being handled", err)
	case <-time.After(300 * time.Millisecond):
	}

	if _, err := io.WriteString(conn, body[5:]); err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(conn).ReadString('\n'); err != nil {
		t.Fatalf("no answer to the request in flight: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve didn't return once the request was answered")
	}
}
