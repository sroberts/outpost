package bus

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// CloudEventsSpecVersion is the CloudEvents specification version Outpost uses.
const CloudEventsSpecVersion = "1.0"

// Event is a CloudEvents 1.0 envelope in JSON structured mode.
type Event struct {
	SpecVersion     string          `json:"specversion"`
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Type            string          `json:"type"`
	Time            time.Time       `json:"time"`
	Subject         string          `json:"subject,omitempty"`
	DataContentType string          `json:"datacontenttype,omitempty"`
	Data            json.RawMessage `json:"data,omitempty"`
	OutpostUser     string          `json:"outpostuser,omitempty"`
	Extensions      map[string]any  `json:"-"`
}

// MarshalJSON encodes Event in CloudEvents 1.0 JSON structured mode, preserving
// any extra extension attributes at the top level.
func (e Event) MarshalJSON() ([]byte, error) {
	m := make(map[string]any, 9+len(e.Extensions))
	for k, v := range e.Extensions {
		m[k] = v
	}
	specVersion := e.SpecVersion
	if specVersion == "" {
		specVersion = CloudEventsSpecVersion
	}
	m["specversion"] = specVersion
	m["id"] = e.ID
	m["source"] = e.Source
	m["type"] = e.Type
	if !e.Time.IsZero() {
		m["time"] = e.Time.UTC().Format(time.RFC3339Nano)
	}
	if e.Subject != "" {
		m["subject"] = e.Subject
	}
	if e.DataContentType != "" {
		m["datacontenttype"] = e.DataContentType
	}
	if len(e.Data) > 0 {
		m["data"] = e.Data
	}
	if e.OutpostUser != "" {
		m["outpostuser"] = e.OutpostUser
	}
	return json.Marshal(m)
}

// UnmarshalJSON decodes a CloudEvents 1.0 JSON structured payload, keeping any
// unknown extension attributes in Extensions.
func (e *Event) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*e = Event{}
	strField := func(key string) (string, error) {
		v, ok := raw[key]
		if !ok {
			return "", nil
		}
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return "", fmt.Errorf("field %q: %w", key, err)
		}
		delete(raw, key)
		return s, nil
	}
	var err error
	if e.SpecVersion, err = strField("specversion"); err != nil {
		return err
	}
	if e.ID, err = strField("id"); err != nil {
		return err
	}
	if e.Source, err = strField("source"); err != nil {
		return err
	}
	if e.Type, err = strField("type"); err != nil {
		return err
	}
	if e.Subject, err = strField("subject"); err != nil {
		return err
	}
	if e.DataContentType, err = strField("datacontenttype"); err != nil {
		return err
	}
	if e.OutpostUser, err = strField("outpostuser"); err != nil {
		return err
	}
	if tsRaw, ok := raw["time"]; ok {
		delete(raw, "time")
		var ts string
		if err := json.Unmarshal(tsRaw, &ts); err != nil {
			return fmt.Errorf("field \"time\": %w", err)
		}
		if ts != "" {
			parsed, err := time.Parse(time.RFC3339Nano, ts)
			if err != nil {
				return fmt.Errorf("field \"time\": %w", err)
			}
			e.Time = parsed
		}
	}
	if dataRaw, ok := raw["data"]; ok {
		delete(raw, "data")
		e.Data = append(json.RawMessage(nil), dataRaw...)
	}
	if len(raw) > 0 {
		e.Extensions = make(map[string]any, len(raw))
		for k, v := range raw {
			var anyVal any
			if err := json.Unmarshal(v, &anyVal); err != nil {
				return fmt.Errorf("extension %q: %w", k, err)
			}
			e.Extensions[k] = anyVal
		}
	}
	return nil
}

// Validate checks that e carries the required CloudEvents 1.0 attributes.
func (e Event) Validate() error {
	if e.SpecVersion != "" && e.SpecVersion != CloudEventsSpecVersion {
		return fmt.Errorf("specversion must be %q, got %q", CloudEventsSpecVersion, e.SpecVersion)
	}
	if strings.TrimSpace(e.ID) == "" {
		return errors.New("event id is required")
	}
	if strings.TrimSpace(e.Source) == "" {
		return errors.New("event source is required")
	}
	if strings.TrimSpace(e.Type) == "" {
		return errors.New("event type is required")
	}
	return nil
}

// NewEvent constructs a CloudEvents 1.0 event with generated ID and UTC timestamp.
func NewEvent(app, object, action, version, user, subjectID string, data any) (Event, error) {
	if version == "" {
		version = "v1"
	}
	var raw json.RawMessage
	if data != nil {
		if existing, ok := data.(json.RawMessage); ok {
			raw = existing
		} else {
			b, err := json.Marshal(data)
			if err != nil {
				return Event{}, fmt.Errorf("marshal event data: %w", err)
			}
			raw = b
		}
	}
	return Event{
		SpecVersion:     CloudEventsSpecVersion,
		ID:              uuid.NewString(),
		Source:          "outpost/" + app,
		Type:            fmt.Sprintf("outpost.%s.%s.%s.%s", app, object, action, version),
		Time:            time.Now().UTC(),
		Subject:         subjectID,
		DataContentType: "application/json",
		Data:            raw,
		OutpostUser:     user,
	}, nil
}

// MaxSubjectTokens is the longest event subject the OUTPOST stream stores.
const MaxSubjectTokens = 6

// ValidateSubject checks that subject is a valid concrete Outpost event subject
// (outpost.<app>.<object>.<action>[...]) and not in the reserved DLQ namespace.
func ValidateSubject(subject string) error {
	if subject == "" {
		return errors.New("subject is required")
	}
	tokens := strings.Split(subject, ".")
	if len(tokens) < 4 || tokens[0] != "outpost" {
		return fmt.Errorf("subject %q: want outpost.<app>.<object>.<action>", subject)
	}
	// The OUTPOST stream only captures 4-6 token subjects (see ensureStreams),
	// so anything longer would be refused by JetStream with no stream to hold it.
	if len(tokens) > MaxSubjectTokens {
		return fmt.Errorf("subject %q: at most %d tokens (outpost.<app>.<object>.<action> plus two more)", subject, MaxSubjectTokens)
	}
	if tokens[1] == "dlq" {
		return fmt.Errorf("subject %q: outpost.dlq.* is reserved for dead letters", subject)
	}
	for _, tok := range tokens {
		if tok == "" || strings.ContainsAny(tok, " \t\r\n*>") {
			return fmt.Errorf("subject %q: invalid token %q", subject, tok)
		}
	}
	return nil
}

// ValidatePattern checks a subject filter an operator asked to watch, such as
// outpost.> or outpost.*.notification.>: it has to stay under outpost., with
// whole tokens, '*' and a trailing '>' only.
func ValidatePattern(pattern string) error {
	tokens := strings.Split(pattern, ".")
	if len(tokens) < 2 || tokens[0] != "outpost" {
		return fmt.Errorf("subject %q must start with \"outpost.\"", pattern)
	}
	for i, tok := range tokens {
		switch {
		case tok == ">" && i == len(tokens)-1, tok == "*":
		case tok == "" || strings.ContainsAny(tok, " \t\r\n*>"):
			return fmt.Errorf("subject %q: invalid token %q", pattern, tok)
		}
	}
	return nil
}

// MatchSubject reports whether a concrete NATS subject matches a NATS pattern
// (supporting single-token '*' and trailing multi-token '>').
func MatchSubject(pattern, subject string) bool {
	if pattern == "" || pattern == ">" {
		return true
	}
	pToks := strings.Split(pattern, ".")
	sToks := strings.Split(subject, ".")
	for i, pt := range pToks {
		if pt == ">" {
			return i < len(sToks)
		}
		if i >= len(sToks) {
			return false
		}
		if pt != "*" && pt != sToks[i] {
			return false
		}
	}
	return len(pToks) == len(sToks)
}

// ConsumerName returns the deterministic JetStream durable consumer name for
// app's subscription to filterSubject.
func ConsumerName(app, filterSubject string) string {
	trimmed := strings.TrimPrefix(filterSubject, "outpost.")
	var b strings.Builder
	b.WriteString(sanitizeConsumerPart(app))
	b.WriteByte('-')
	tokens := strings.Split(trimmed, ".")
	for i, tok := range tokens {
		if i > 0 {
			b.WriteByte('-')
		}
		switch tok {
		case "*":
			b.WriteString("any")
		case ">":
			b.WriteString("all")
		default:
			b.WriteString(sanitizeConsumerPart(tok))
		}
	}
	return b.String()
}

func sanitizeConsumerPart(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
