package gateway

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// softKey is a security key in software: an ECDSA P-256 credential that
// answers create and get the way a browser hands an authenticator's answer
// back, so the gateway's tests check real signatures end to end. It makes
// "none" attestation, as a browser does when the portal asks for none.
type softKey struct {
	t       *testing.T
	priv    *ecdsa.PrivateKey
	credID  []byte
	counter uint32
	// origin is where the browser says the page was; rpID is what the
	// authenticator hashes into its data.
	origin, rpID string
	// flags are added to user presence and verification: the backup bits.
	flags byte
}

const (
	flagUP = 0x01
	flagUV = 0x04
	flagBE = 0x08
	flagBS = 0x10
	flagAT = 0x40
)

func newSoftKey(t *testing.T, origin, rpID string) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	return &softKey{t: t, priv: priv, credID: id, origin: origin, rpID: rpID}
}

var b64u = base64.RawURLEncoding

// cose is the public key as COSE_Key: EC2, ES256, P-256.
func (k *softKey) cose() []byte {
	pub, err := k.priv.PublicKey.ECDH()
	if err != nil {
		k.t.Fatal(err)
	}
	raw := pub.Bytes() // 0x04 || X || Y
	b, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: raw[1:33], -3: raw[33:65]})
	if err != nil {
		k.t.Fatal(err)
	}
	return b
}

func (k *softKey) authData(attested bool) []byte {
	rp := sha256.Sum256([]byte(k.rpID))
	flags := byte(flagUP|flagUV) | k.flags
	if attested {
		flags |= flagAT
	}
	out := append([]byte{}, rp[:]...)
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, k.counter)
	if attested {
		out = append(out, make([]byte, 16)...) // AAGUID: none, as with "none" attestation
		out = binary.BigEndian.AppendUint16(out, uint16(len(k.credID)))
		out = append(out, k.credID...)
		out = append(out, k.cose()...)
	}
	return out
}

func (k *softKey) clientData(kind, challenge string) []byte {
	b, err := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": k.origin, "crossOrigin": false})
	if err != nil {
		k.t.Fatal(err)
	}
	return b
}

// options reads the challenge out of what the server handed the browser.
func (k *softKey) challenge(options string) string {
	k.t.Helper()
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal([]byte(options), &o); err != nil || o.PublicKey.Challenge == "" {
		k.t.Fatalf("no challenge in %q: %v", options, err)
	}
	return o.PublicKey.Challenge
}

// create answers navigator.credentials.create, as keys.js posts it.
func (k *softKey) create(options string) string {
	k.t.Helper()
	cd := k.clientData("webauthn.create", k.challenge(options))
	att, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": k.authData(true)})
	if err != nil {
		k.t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{
		"id": b64u.EncodeToString(k.credID), "rawId": b64u.EncodeToString(k.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64u.EncodeToString(cd),
			"attestationObject": b64u.EncodeToString(att),
			"transports":        []string{"usb", "nfc"},
		},
		"clientExtensionResults": map[string]any{},
	})
	if err != nil {
		k.t.Fatal(err)
	}
	return string(b)
}

// get answers navigator.credentials.get, moving the counter on first, as a
// real key does.
func (k *softKey) get(options string) string {
	k.t.Helper()
	k.counter++
	return k.sign(k.challenge(options))
}

// sign answers a challenge with the counter as it stands.
func (k *softKey) sign(challenge string) string {
	k.t.Helper()
	cd := k.clientData("webauthn.get", challenge)
	ad := k.authData(false)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, digest[:])
	if err != nil {
		k.t.Fatal(err)
	}
	b, err := json.Marshal(map[string]any{
		"id": b64u.EncodeToString(k.credID), "rawId": b64u.EncodeToString(k.credID), "type": "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64u.EncodeToString(cd),
			"authenticatorData": b64u.EncodeToString(ad),
			"signature":         b64u.EncodeToString(sig),
		},
		"clientExtensionResults": map[string]any{},
	})
	if err != nil {
		k.t.Fatal(err)
	}
	return string(b)
}
