package mcpagg

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
)

// ErrTooLarge is a reply, or one event in it, over the limit it was read with.
var ErrTooLarge = errors.New("reply is over the size limit")

// ErrNoAnswer is a reply that ended without the response it was read for.
var ErrNoAnswer = errors.New("reply has no response to the request")

// readReply reads a service's reply to the request with the given id, which
// Streamable HTTP lets a server send as one JSON body or as a stream of
// server-sent events. In a stream, the service may send requests of its own
// before the answer; each is handed to onRequest, which the client uses to
// decline them, so the service isn't left waiting. Notifications are
// dropped. At most limit bytes are read in all.
func readReply(contentType string, body io.Reader, limit int64, id json.RawMessage, onRequest func(message)) (Response, error) {
	r := &io.LimitedReader{R: body, N: limit + 1}
	mt, _, _ := mime.ParseMediaType(contentType)
	if mt != "text/event-stream" {
		b, err := io.ReadAll(r)
		if err != nil {
			return Response{}, err
		}
		if int64(len(b)) > limit {
			return Response{}, ErrTooLarge
		}
		return answerIn(b, id)
	}

	sc := bufio.NewScanner(r)
	// One event can be as large as the whole reply.
	sc.Buffer(make([]byte, 0, 64<<10), int(min(limit+1, 1<<30)))
	var data bytes.Buffer
	flush := func() (Response, bool, error) {
		defer data.Reset()
		if data.Len() == 0 {
			return Response{}, false, nil
		}
		var m message
		if json.Unmarshal(data.Bytes(), &m) != nil {
			// A stream may carry events that aren't JSON-RPC, such as a
			// priming event with no data worth reading.
			return Response{}, false, nil
		}
		switch {
		case m.isResponse() && SameID(m.ID, id):
			return Response{JSONRPC: "2.0", ID: m.ID, Result: m.Result, Error: m.Error}, true, nil
		case m.isRequest() && onRequest != nil:
			onRequest(m)
		}
		return Response{}, false, nil
	}
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			if resp, ok, err := flush(); ok || err != nil {
				return resp, err
			}
			continue
		}
		if d, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.Write(bytes.TrimPrefix(d, []byte(" ")))
		}
		// event:, id:, retry: and comments say nothing a client of tools
		// needs; resuming a stream is gone in 2026-07-28 and not used here.
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) || r.N <= 0 {
			return Response{}, ErrTooLarge
		}
		return Response{}, err
	}
	if r.N <= 0 {
		return Response{}, ErrTooLarge
	}
	// A stream that ends without a blank line still delivers its last event.
	if resp, ok, err := flush(); ok || err != nil {
		return resp, err
	}
	return Response{}, ErrNoAnswer
}

// answerIn finds the response to id in a JSON body.
func answerIn(b []byte, id json.RawMessage) (Response, error) {
	var m message
	if err := json.Unmarshal(b, &m); err != nil {
		return Response{}, fmt.Errorf("reply isn't JSON-RPC: %w", err)
	}
	if !m.isResponse() {
		return Response{}, ErrNoAnswer
	}
	// A response with a null id is a server saying it couldn't read the
	// request; it answers this one as much as any could.
	if !SameID(m.ID, id) && !bytes.Equal(bytes.TrimSpace(m.ID), []byte("null")) {
		return Response{}, ErrNoAnswer
	}
	return Response{JSONRPC: "2.0", ID: m.ID, Result: m.Result, Error: m.Error}, nil
}
