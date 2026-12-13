package bus

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// An app may publish only what it declares, and a notification: an event
// it never declared is refused by the broker, so its manifest says all it
// can emit (#215).
func TestPublishes_OnlyWhatsDeclared(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{{Name: "domestique", Publishes: []string{"workout.moved"}}, {Name: "quiet"}}); err != nil {
		t.Fatal(err)
	}
	publish := func(app, subject string) error {
		t.Helper()
		js, err := jetstream.New(connectApp(t, b, app))
		if err != nil {
			t.Fatal(err)
		}
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		_, err = js.Publish(pctx, subject, []byte(`{"specversion":"1.0","id":"`+subject+`","source":"outpost/`+app+`","type":"t"}`))
		return err
	}

	if err := publish("domestique", "outpost.domestique.workout.moved"); err != nil {
		t.Errorf("a declared publish was refused: %v", err)
	}
	if err := publish("domestique", "outpost.domestique.notification.created"); err != nil {
		t.Errorf("a notification was refused: %v", err)
	}
	if err := publish("quiet", "outpost.quiet.notification.created"); err != nil {
		t.Errorf("an app with no [bus] couldn't send a notification: %v", err)
	}
	for app, subj := range map[string]string{
		"domestique": "outpost.domestique.workout.deleted",
		"quiet":      "outpost.quiet.thing.happened",
	} {
		if err := publish(app, subj); err == nil {
			t.Errorf("%s published %s, which it never declared", app, subj)
		}
	}
	for _, subj := range []string{"outpost.domestique.workout.deleted", "outpost.quiet.thing.happened"} {
		if evs := eventsOn(t, b, subj); len(evs) != 0 {
			t.Errorf("%s stored %d events", subj, len(evs))
		}
	}
}

// Declaring another event mints new credentials that may publish it.
func TestPublishes_ChangingThemRemintsCreds(t *testing.T) {
	ctx := context.Background()
	b := openTestBus(t)
	if err := b.SyncApps(ctx, []AppDecl{{Name: "app", Publishes: []string{"a.b"}}}); err != nil {
		t.Fatal(err)
	}
	before := b.apps["app"].rev
	if err := b.SyncApps(ctx, []AppDecl{{Name: "app", Publishes: []string{"a.b", "a.c"}}}); err != nil {
		t.Fatal(err)
	}
	if b.apps["app"].rev == before {
		t.Fatal("adding a publish didn't change the credentials' revision")
	}
	creds, err := os.ReadFile(b.apps["app"].credsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(creds), "JWT") {
		t.Fatal("no creds written")
	}
	pubs, _, err := credsGrant(b.apps["app"].credsPath, "app")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pubs, ",") != "a.b,a.c" {
		t.Errorf("creds grant %v, want a.b and a.c", pubs)
	}
}
