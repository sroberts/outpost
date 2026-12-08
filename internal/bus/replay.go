package bus

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// An app publishes to NATS with its own credentials and may set any header,
// so Outpost-Replayed-From-DLQ alone would let it pass a fresh event off as a
// replay (#204). DLQReplay signs what it writes with a key only the daemon
// holds, and readers believe the header only when the signature checks out.
//
// The signature covers the dead letter, the subject and the replay's own
// Nats-Msg-Id. Copying a real replay's headers onto another subject fails;
// copying them onto the same subject is caught by JetStream's duplicate
// window, and past it can only repeat a replay that did happen.

// replayKey is derived from the admin seed, which persists in the bus's auth
// file, so replays signed before a restart still read as replays after it.
func (a *authMaterial) replayKey() []byte {
	sum := sha256.Sum256([]byte("outpost-bus-replay\x00" + a.adminSeed))
	return sum[:]
}

func (a *authMaterial) replaySig(dlqID, subject, msgID string) string {
	mac := hmac.New(sha256.New, a.replayKey())
	mac.Write([]byte(dlqID))
	mac.Write([]byte{0})
	mac.Write([]byte(subject))
	mac.Write([]byte{0})
	mac.Write([]byte(msgID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// replayedFrom is the dead letter a message was replayed from, or "" when it
// doesn't carry the daemon's signature for that claim.
func (a *authMaterial) replayedFrom(subject string, h nats.Header) string {
	id := h.Get(hdrReplayedFromDLQ)
	if id == "" {
		return ""
	}
	want := a.replaySig(id, subject, h.Get(jetstream.MsgIDHeader))
	if !hmac.Equal([]byte(want), []byte(h.Get(hdrReplaySig))) {
		return ""
	}
	return id
}
