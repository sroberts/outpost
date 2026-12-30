package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// taggedRepos is GitHub with releases of o/<repo> by tag, and a latest, for
// an update that asks for one release by name.
func taggedRepos(t *testing.T, latest map[string]string, binaries map[string][]byte) {
	t.Helper()
	asset := fmt.Sprintf("svc-%s-%s", runtime.GOOS, runtime.GOARCH)
	var srv *httptest.Server
	release := func(w http.ResponseWriter, repo, tag string) {
		if _, ok := binaries[repo+"@"+tag]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag,
			"assets": []map[string]any{{
				"name":                 asset,
				"browser_download_url": srv.URL + "/dl/" + repo + "/" + tag,
				"size":                 len(binaries[repo+"@"+tag]),
			}},
		})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/o/{repo}/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		release(w, r.PathValue("repo"), latest[r.PathValue("repo")])
	})
	mux.HandleFunc("/repos/o/{repo}/releases/tags/{tag}", func(w http.ResponseWriter, r *http.Request) {
		release(w, r.PathValue("repo"), r.PathValue("tag"))
	})
	mux.HandleFunc("/repos/o/{repo}/contents/outpost.toml", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/dl/{repo}/{tag}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(binaries[r.PathValue("repo")+"@"+r.PathValue("tag")])
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	useFakeGitHub(t, srv)
}

// After `restore --outpost` onto a new machine, the manifests name each
// app's release and bin/ doesn't exist. update --all puts each binary back
// at the release recorded, not the latest, since that's what wrote the data
// about to be restored.
func TestUpdateAll_ReinstallsMissingBinariesAtTheirRelease(t *testing.T) {
	home := t.TempDir()
	current := installFrom(t, home, "current", "a", []byte("old"), "v2.0.0")
	behind := installFrom(t, home, "behind", "b", []byte("old"), "v1.0.0")
	if err := os.RemoveAll(filepath.Join(home, "bin")); err != nil {
		t.Fatal(err)
	}
	taggedRepos(t,
		map[string]string{"a": "v2.0.0", "b": "v1.1.0"},
		map[string][]byte{"a@v2.0.0": []byte("a2"), "b@v1.0.0": []byte("b1"), "b@v1.1.0": []byte("b11")})

	stdout, stderr, err := runCLI(t, home, "update", "--all")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, stdout, stderr)
	}
	if got := readFile(t, filepath.Join(home, "bin", "current")); got != "a2" {
		t.Errorf("current's binary = %q; want v2.0.0's", got)
	}
	if got := readFile(t, filepath.Join(home, "bin", "behind")); got != "b1" {
		t.Errorf("behind's binary = %q; want v1.0.0's, the release recorded", got)
	}
	for path, want := range map[string]string{current: "v2.0.0", behind: "v1.0.0"} {
		if got := releaseOf(t, path); got != want {
			t.Errorf("%s records %s; want %s", filepath.Base(path), got, want)
		}
	}
	if !strings.Contains(stdout, "Reinstalled: ") || !strings.Contains(stdout, "behind (v1.0.0)") || !strings.Contains(stdout, "current (v2.0.0)") {
		t.Errorf("output doesn't list what was reinstalled:\n%s", stdout)
	}
	if strings.Contains(stdout, "Nothing to update") {
		t.Errorf("output says nothing was done:\n%s", stdout)
	}
}

// A single update with no bin/ at all still installs: the lock it takes
// lives in that directory.
func TestUpdate_InstallsWithNoBinDirectory(t *testing.T) {
	home := t.TempDir()
	path := installFrom(t, home, "svc", "a", []byte("old"), "v1.0.0")
	if err := os.RemoveAll(filepath.Join(home, "bin")); err != nil {
		t.Fatal(err)
	}
	taggedRepos(t, map[string]string{"a": "v1.0.0"}, map[string][]byte{"a@v1.0.0": []byte("a1")})

	if _, stderr, err := runCLI(t, home, "update", "svc", "--to", "v1.0.0", "--force", "--no-backup"); err != nil {
		t.Fatalf("update: %v\n%s", err, stderr)
	}
	if got := readFile(t, filepath.Join(home, "bin", "svc")); got != "a1" {
		t.Errorf("binary = %q", got)
	}
	if got := releaseOf(t, path); got != "v1.0.0" {
		t.Errorf("records %s", got)
	}
	fi, err := os.Stat(filepath.Join(home, "bin"))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("bin/ = %v, %v; want a 0700 directory", fi, err)
	}
}
