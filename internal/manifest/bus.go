package manifest

import (
	"fmt"
	"strings"
)

// Bus declares which events a service publishes and subscribes to on Outpost's
// event bus. Publishes are relative to outpost.<service>. (for example
// "workout.moved"); Subscribes are full subjects starting with "outpost."
// (for example "outpost.span.proposal.accepted" or "outpost.domestique.>").
type Bus struct {
	Publishes  []string `toml:"publishes"`
	Subscribes []string `toml:"subscribes"`
}

// BusPublishSubjects returns the full NATS subjects this service declared
// under [bus].publishes, prefixed with "outpost.<name>.".
func (s *Service) BusPublishSubjects() []string {
	if len(s.Bus.Publishes) == 0 {
		return nil
	}
	out := make([]string, 0, len(s.Bus.Publishes))
	for _, p := range s.Bus.Publishes {
		out = append(out, "outpost."+s.Name+"."+p)
	}
	return out
}

// BusSubscribeSubjects returns the subjects this service declared under
// [bus].subscribes.
func (s *Service) BusSubscribeSubjects() []string {
	if len(s.Bus.Subscribes) == 0 {
		return nil
	}
	out := make([]string, len(s.Bus.Subscribes))
	copy(out, s.Bus.Subscribes)
	return out
}

func (s *Service) validateBus() []error {
	var errs []error

	seenPub := make(map[string]bool, len(s.Bus.Publishes))
	for _, p := range s.Bus.Publishes {
		if err := validateBusPublish(p); err != nil {
			errs = append(errs, fmt.Errorf("bus.publishes %q: %w", p, err))
			continue
		}
		if seenPub[p] {
			errs = append(errs, fmt.Errorf("bus.publishes %q: duplicate entry", p))
			continue
		}
		seenPub[p] = true
	}

	seenSub := make(map[string]bool, len(s.Bus.Subscribes))
	for _, sub := range s.Bus.Subscribes {
		if err := validateBusSubscribe(sub); err != nil {
			errs = append(errs, fmt.Errorf("bus.subscribes %q: %w", sub, err))
			continue
		}
		if seenSub[sub] {
			errs = append(errs, fmt.Errorf("bus.subscribes %q: duplicate entry", sub))
			continue
		}
		seenSub[sub] = true
	}

	return errs
}

// validateBusPublish checks a publish suffix like "workout.moved".
func validateBusPublish(entry string) error {
	if entry == "" {
		return fmt.Errorf("must not be empty")
	}
	if strings.HasPrefix(entry, "outpost.") {
		return fmt.Errorf("omit the outpost.<app>. prefix (write %q as <object>.<action>)", entry)
	}
	tokens := strings.Split(entry, ".")
	if len(tokens) < 2 {
		return fmt.Errorf("want <object>.<action>, like workout.moved")
	}
	for _, tok := range tokens {
		if !validBusToken(tok) {
			return fmt.Errorf("token %q must use only lowercase letters, digits, '-' or '_' (no wildcards)", tok)
		}
	}
	return nil
}

// validateBusSubscribe checks a declared subscription subject like
// "outpost.span.proposal.accepted" or "outpost.domestique.>".
func validateBusSubscribe(sub string) error {
	if sub == "" {
		return fmt.Errorf("must not be empty")
	}
	tokens := strings.Split(sub, ".")
	if len(tokens) < 2 || tokens[0] != "outpost" {
		return fmt.Errorf("must start with \"outpost.\" (for example outpost.span.proposal.accepted)")
	}
	if tokens[1] == "dlq" {
		return fmt.Errorf("outpost.dlq.* is reserved for Outpost's dead-letter queue")
	}
	for i, tok := range tokens[1:] {
		if tok == ">" {
			if i != len(tokens)-2 {
				return fmt.Errorf("wildcard '>' may only be the last token")
			}
			continue
		}
		if tok == "*" {
			continue
		}
		if !validBusToken(tok) {
			return fmt.Errorf("token %q must use only lowercase letters, digits, '-', '_', '*' or trailing '>'", tok)
		}
	}
	return nil
}

func validBusToken(tok string) bool {
	if tok == "" {
		return false
	}
	for _, r := range tok {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}
