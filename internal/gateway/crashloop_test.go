package gateway

import (
	"strings"
	"testing"
	"time"

	"github.com/sroberts/outpost/internal/supervisor"
)

// An app in a crash loop reads as down, is counted with the down, and the
// home page watches for it to come back every 30s rather than every 3 (#173).
func TestCrashLoop_ShownDownAndPolledSlowly(t *testing.T) {
	h, _ := actionHarness(t)
	h.withServices(supervisor.ServiceStatus{Name: "yarr", Status: "failed", Desired: "running", RestartCount: 5, NextAttempt: time.Now().Add(time.Minute)})
	page := body(t, h.login(h.client(true), "root", "", "/"))
	row := rowOf(t, page, "yarr")
	if !strings.Contains(row, "Down") || !strings.Contains(row, "Crashed 5 times") || strings.Contains(row, "Restarting") {
		t.Errorf("a crash-looping app's row:\n%s", row)
	}
	if !strings.Contains(page, "1 down") || strings.Contains(page, "1 starting") {
		t.Error("the crash loop isn't counted as down")
	}
	if !strings.Contains(page, `data-every="30"`) || !strings.Contains(page, `content="30"`) {
		t.Error("the page doesn't poll slowly for a crash loop")
	}
}

// An app restarting after one crash may be up in seconds: it's still
// starting, and the page still watches every 3s.
func TestCrashLoop_FirstCrashStillPollsFast(t *testing.T) {
	h, _ := actionHarness(t)
	h.withServices(supervisor.ServiceStatus{Name: "yarr", Status: "failed", Desired: "running", RestartCount: 1, NextAttempt: time.Now().Add(time.Minute)})
	page := body(t, h.login(h.client(true), "root", "", "/"))
	if !strings.Contains(rowOf(t, page, "yarr"), "Restarting") {
		t.Error("one crash isn't Restarting")
	}
	if !strings.Contains(page, `data-every="3"`) || !strings.Contains(page, `content="3"`) {
		t.Error("the page doesn't poll every 3s for a restart")
	}
}

// A crash loop doesn't slow the polling for something else under way.
func TestCrashLoop_DoesntSlowOtherPolling(t *testing.T) {
	h, _ := actionHarness(t)
	h.withServices(
		supervisor.ServiceStatus{Name: "yarr", Status: "failed", Desired: "running", RestartCount: 5, NextAttempt: time.Now().Add(time.Minute)},
		supervisor.ServiceStatus{Name: "sous", Status: "starting", Desired: "running"},
	)
	page := body(t, h.login(h.client(true), "root", "", "/"))
	if !strings.Contains(page, `data-every="3"`) {
		t.Error("an app starting is polled slowly because another is looping")
	}
}

// Halted after its crashes, an app won't come back on its own: no polling.
func TestCrashLoop_HaltedIsNotPolled(t *testing.T) {
	h, _ := actionHarness(t)
	h.withServices(supervisor.ServiceStatus{Name: "yarr", Status: "failed", Desired: "running", RestartCount: 5, Halted: true})
	page := body(t, h.login(h.client(true), "root", "", "/"))
	if strings.Contains(page, "data-every=") {
		t.Error("a halted app is polled")
	}
}
