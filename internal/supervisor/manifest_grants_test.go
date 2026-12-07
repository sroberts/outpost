package supervisor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/sroberts/outpost/internal/manifest"
)

// A running service switched to visibility = "gateway" loses its tailnet
// node at once, not whenever the process next restarts: with no
// tailscale_name to change, nothing else would restart it.
func TestVisibility_SwitchToGatewayDropsTheNode(t *testing.T) {
	h, tn := tailnetHarness(t)
	h.sup.manifestOpts = manifest.Options{Gateway: true}
	write := func(extra string) {
		t.Helper()
		body := fmt.Sprintf("runtime = \"process\"\nbinary = \"/usr/bin/true\"\nport = 9311\nstorage = %q\n%s\n",
			filepath.Join(h.dir, "data", "app"), extra)
		if err := os.WriteFile(filepath.Join(h.dir, "services", "app.toml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("")
	h.apply()
	h.tick()
	h.tick()
	if _, _, live := tn.counts("app"); !live {
		t.Fatal("app never joined the tailnet")
	}

	write(`visibility = "gateway"`)
	h.apply()
	h.tick()
	h.tick()
	if got := h.rt.startCount("app"); got != 1 {
		t.Errorf("start count = %d; want 1, the switch alone restarting nothing", got)
	}
	if _, detached, live := tn.counts("app"); live || detached == 0 {
		t.Errorf("after switching to gateway: detached=%d live=%v; want the node gone", detached, live)
	}
}

// Forgetting a removed service tells whoever keeps decisions about it.
func TestForget_RunsOnForget(t *testing.T) {
	h := newHarness(t)
	var forgot []string
	h.sup.onForget = func(name string) { forgot = append(forgot, name) }
	h.writeManifest("alpha", "")
	h.apply()
	h.tick()
	h.removeManifest("alpha")
	if err := h.sup.Forget(context.Background(), "alpha"); err != nil {
		t.Fatal(err)
	}
	if len(forgot) != 1 || forgot[0] != "alpha" {
		t.Errorf("OnForget got %q; want alpha", forgot)
	}
	// A refused forget, of a service still declared, tells no one.
	h.writeManifest("beta", "")
	h.apply()
	if err := h.sup.Forget(context.Background(), "beta"); err == nil {
		t.Fatal("forgetting a declared service succeeded")
	}
	if len(forgot) != 1 {
		t.Errorf("OnForget ran for a refused forget: %q", forgot)
	}
}
