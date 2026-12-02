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
}
