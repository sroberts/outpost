package gateway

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
// closes auth.db as soon as it does. http.Server.Serve itself returns the
// moment Shutdown starts.
func TestServe_WaitsForRequestsInFlight(t *testing.T) {
	h := newHarness(t)
	if err := h.g.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.g.Serve(ctx) }()

	conn, err := net.Dial("tcp", h.g.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := "username=root&password=nope"
	// The headers and part of the form: the handler is left reading the rest.
	if _, err := fmt.Fprintf(conn, "POST /login HTTP/1.1\r\nHost: outpost.test\r\nOrigin: %s\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\n\r\n%s",
		portal, len(body), body[:5]); err != nil {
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
