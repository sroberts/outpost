package gateway

import (
	"errors"
	"testing"
)

// An error with no text used to panic on msg[:1] where the AI and secrets
// pages word a refusal; sentence guards the empty case for both.
func TestSecretError_EmptyMessageDoesNotPanic(t *testing.T) {
	if got := secretError(errors.New("")); got != "." {
		t.Fatalf("secretError(empty) = %q, want %q", got, ".")
	}
}
