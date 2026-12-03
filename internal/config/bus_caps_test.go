package config

import (
	"path/filepath"
	"testing"
)

// The bus's size caps (#191): defaults, units, bounds, and the event cap
// fitting inside both streams.
func TestBus_SizeCaps(t *testing.T) {
	var b Bus
	if b.MaxEventsBytes() != 1<<30 || b.MaxDeadLetterBytes() != 256<<20 || b.MaxEventBytes() != 1<<20 {
		t.Errorf("defaults = %d, %d, %d", b.MaxEventsBytes(), b.MaxDeadLetterBytes(), b.MaxEventBytes())
	}
	b = Bus{MaxEventsMB: 64, MaxDeadLetterMB: 8, MaxEventKB: 2048}
	if b.MaxEventsBytes() != 64<<20 || b.MaxDeadLetterBytes() != 8<<20 || b.MaxEventBytes() != 2<<20 {
		t.Errorf("set = %d, %d, %d", b.MaxEventsBytes(), b.MaxDeadLetterBytes(), b.MaxEventBytes())
	}

	for _, b := range []Bus{
		{MaxEventsMB: -1},
		{MaxDeadLetterMB: -1},
		{MaxEventKB: -1},
		{MaxEventKB: 8193},
		{MaxEventsMB: maxBusStreamMB + 1},
		{MaxEventsMB: 1, MaxEventKB: 2048},     // an event bigger than the stream
		{MaxDeadLetterMB: 1, MaxEventKB: 2048}, // or than the dead letters
	} {
		if err := (Config{Bus: b}).Validate(); err == nil {
			t.Errorf("%+v was accepted", b)
		}
	}
	for _, b := range []Bus{
		{MaxEventsMB: 1, MaxDeadLetterMB: 1, MaxEventKB: 1024},
		{MaxEventKB: 8192},
		{MaxEventsMB: 4096, MaxDeadLetterMB: 512},
	} {
		if err := (Config{Bus: b}).Validate(); err != nil {
			t.Errorf("%+v: %v", b, err)
		}
	}

	path := filepath.Join(t.TempDir(), "config.toml")
	c := Defaults()
	c.Bus = Bus{MaxEventsMB: 2048, MaxDeadLetterMB: 128, MaxEventKB: 512}
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bus != c.Bus {
		t.Errorf("loaded %+v, saved %+v", got.Bus, c.Bus)
	}
}
