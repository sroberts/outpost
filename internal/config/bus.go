package config

import (
	"fmt"
	"net"
	"strings"
	"time"
)

// DefaultBusListen is where the embedded NATS server listens unless [bus] says.
const DefaultBusListen = "127.0.0.1:47904"

// DefaultBusRetentionDays is how long JetStream retains events by default.
const DefaultBusRetentionDays = 7

// DefaultBusMaxDeliver is how many failed deliveries move an event to the DLQ.
const DefaultBusMaxDeliver = 5

// Default size caps. Retention bounds the streams by age, not size, so
// without these one app publishing in a loop could fill the disk.
const (
	DefaultBusMaxEventsMB     = 1024 // the OUTPOST stream, 1 GiB
	DefaultBusMaxDeadLetterMB = 256  // the OUTPOST_DLQ stream
	DefaultBusMaxEventKB      = 1024 // one event, the broker's own default
	// maxBusEventKB is as large as one event may be set: NATS advises
	// against messages past a few MiB, and every subscriber holds each one
	// in memory.
	maxBusEventKB = 8192
	// maxBusStreamMB is a sanity bound on a stream's cap, 1 TiB.
	maxBusStreamMB = 1 << 20
)

// Bus configures Outpost's embedded NATS/JetStream event bus.
type Bus struct {
	// Listen is the loopback address of the NATS server, which apps are told
	// as OUTPOST_BUS_URL (nats://<listen>).
	Listen string `toml:"listen"`
	// RetentionDays is how many days streams retain events. 0 uses the default (7).
	RetentionDays int `toml:"retention_days"`
	// MaxDeliver is how many failed deliveries send an event to the app's DLQ.
	// 0 uses the default (5).
	MaxDeliver int `toml:"max_deliver"`
	// MaxEventsMB caps the OUTPOST stream's disk use; past it the oldest
	// events go first. 0 uses the default (1024).
	MaxEventsMB int `toml:"max_events_mb"`
	// MaxDeadLetterMB caps the OUTPOST_DLQ stream the same way. 0 uses the
	// default (256).
	MaxDeadLetterMB int `toml:"max_dead_letter_mb"`
	// MaxEventKB is the largest one event may be; a bigger publish is
	// refused. 0 uses the default (1024).
	MaxEventKB int `toml:"max_event_kb"`
}

// ListenAddr is Listen, or the default.
func (b Bus) ListenAddr() string { return orDefault(b.Listen, DefaultBusListen) }

// Retention is the configured stream retention duration.
func (b Bus) Retention() time.Duration {
	days := b.RetentionDays
	if days <= 0 {
		days = DefaultBusRetentionDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// MaxDeliveries is the configured delivery limit before dead-lettering.
func (b Bus) MaxDeliveries() int {
	if b.MaxDeliver <= 0 {
		return DefaultBusMaxDeliver
	}
	return b.MaxDeliver
}

// MaxEventsBytes is the OUTPOST stream's cap in bytes.
func (b Bus) MaxEventsBytes() int64 {
	return int64(orDefaultInt(b.MaxEventsMB, DefaultBusMaxEventsMB)) << 20
}

// MaxDeadLetterBytes is the OUTPOST_DLQ stream's cap in bytes.
func (b Bus) MaxDeadLetterBytes() int64 {
	return int64(orDefaultInt(b.MaxDeadLetterMB, DefaultBusMaxDeadLetterMB)) << 20
}

// MaxEventBytes is the largest one event may be, in bytes.
func (b Bus) MaxEventBytes() int32 {
	return int32(orDefaultInt(b.MaxEventKB, DefaultBusMaxEventKB)) << 10
}

func orDefaultInt(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func (b Bus) validate() error {
	host, port, err := net.SplitHostPort(b.ListenAddr())
	if err != nil {
		return fmt.Errorf("listen %q: want host:port, like %s", b.Listen, DefaultBusListen)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("listen %q: the event bus is for apps on this machine by default, so it has to be a loopback address, like %s", b.Listen, DefaultBusListen)
	}
	if port == "" || port == "0" {
		return fmt.Errorf("listen %q: give a fixed port; apps keep the address across daemon restarts", b.Listen)
	}
	if b.RetentionDays < 0 || b.RetentionDays > 365 {
		return fmt.Errorf("retention_days %d: must be between 1 and 365 (or 0 for the default %d)", b.RetentionDays, DefaultBusRetentionDays)
	}
	if b.MaxDeliver < 0 || b.MaxDeliver > 100 {
		return fmt.Errorf("max_deliver %d: must be between 1 and 100 (or 0 for the default %d)", b.MaxDeliver, DefaultBusMaxDeliver)
	}
	if b.MaxEventsMB < 0 || b.MaxEventsMB > maxBusStreamMB {
		return fmt.Errorf("max_events_mb %d: must be between 1 and %d (or 0 for the default %d)", b.MaxEventsMB, maxBusStreamMB, DefaultBusMaxEventsMB)
	}
	if b.MaxDeadLetterMB < 0 || b.MaxDeadLetterMB > maxBusStreamMB {
		return fmt.Errorf("max_dead_letter_mb %d: must be between 1 and %d (or 0 for the default %d)", b.MaxDeadLetterMB, maxBusStreamMB, DefaultBusMaxDeadLetterMB)
	}
	if b.MaxEventKB < 0 || b.MaxEventKB > maxBusEventKB {
		return fmt.Errorf("max_event_kb %d: must be between 1 and %d (or 0 for the default %d)", b.MaxEventKB, maxBusEventKB, DefaultBusMaxEventKB)
	}
	// A dead letter carries its event, so either stream must hold at least one.
	if ev := int64(b.MaxEventBytes()); ev > b.MaxEventsBytes() || ev > b.MaxDeadLetterBytes() {
		return fmt.Errorf("max_event_kb %d: one event can't be bigger than max_events_mb (%d) or max_dead_letter_mb (%d)", orDefaultInt(b.MaxEventKB, DefaultBusMaxEventKB), orDefaultInt(b.MaxEventsMB, DefaultBusMaxEventsMB), orDefaultInt(b.MaxDeadLetterMB, DefaultBusMaxDeadLetterMB))
	}
	return nil
}

// render writes [bus] only when something in it is set, so a file that
// never mentioned it is written as it was.
func (b Bus) render(out *strings.Builder) {
	if b == (Bus{}) {
		return
	}
	out.WriteString("\n[bus]\n")
	out.WriteString("# Embedded NATS/JetStream event bus. Every app gets OUTPOST_BUS_URL,\n")
	out.WriteString("# OUTPOST_BUS_CREDS and OUTPOST_APP.\n")
	if b.Listen != "" {
		fmt.Fprintf(out, "listen = %q\n", b.Listen)
	}
	if b.RetentionDays != 0 {
		fmt.Fprintf(out, "retention_days = %d\n", b.RetentionDays)
	}
	if b.MaxDeliver != 0 {
		fmt.Fprintf(out, "max_deliver = %d\n", b.MaxDeliver)
	}
	if b.MaxEventsMB != 0 {
		fmt.Fprintf(out, "max_events_mb = %d\n", b.MaxEventsMB)
	}
	if b.MaxDeadLetterMB != 0 {
		fmt.Fprintf(out, "max_dead_letter_mb = %d\n", b.MaxDeadLetterMB)
	}
	if b.MaxEventKB != 0 {
		fmt.Fprintf(out, "max_event_kb = %d\n", b.MaxEventKB)
	}
}
