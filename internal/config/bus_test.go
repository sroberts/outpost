package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBus_Validate(t *testing.T) {
	for _, b := range []Bus{
		{Listen: "0.0.0.0:47904"},
		{Listen: "127.0.0.1:0"},
		{Listen: "47904"},
		{RetentionDays: -1},
		{RetentionDays: 400},
		{MaxDeliver: -1},
		{MaxDeliver: 101},
	} {
		if err := (Config{Bus: b}).Validate(); err == nil {
			t.Errorf("%+v was accepted", b)
		}
	}
	for _, b := range []Bus{
		{},
		{Listen: "127.0.0.1:47999"},
		{Listen: "[::1]:47904"},
		{RetentionDays: 14, MaxDeliver: 3},
	} {
		if err := (Config{Bus: b}).Validate(); err != nil {
			t.Errorf("%+v: %v", b, err)
		}
	}
}

func TestBus_Defaults(t *testing.T) {
	var b Bus
	if b.ListenAddr() != DefaultBusListen {
		t.Errorf("ListenAddr = %q", b.ListenAddr())
	}
	if b.Retention() != 7*24*time.Hour {
		t.Errorf("Retention = %v", b.Retention())
	}
	if b.MaxDeliveries() != 5 {
		t.Errorf("MaxDeliveries = %d", b.MaxDeliveries())
	}
}

func TestBus_RenderRoundTrips(t *testing.T) {
	if strings.Contains(Defaults().Render(), "[bus]") {
		t.Error("[bus] written when unset")
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	c := Defaults()
	c.Bus = Bus{Listen: "127.0.0.1:47910", RetentionDays: 14, MaxDeliver: 3}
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
	if got.Fingerprint() == Defaults().Fingerprint() {
		t.Error("setting [bus] didn't change the fingerprint")
	}
}
