package backup

import (
	"testing"
	"time"
)

func TestList_CarriesTheReleaseFromTheSidecar(t *testing.T) {
	root := t.TempDir()
	storage := seedStorage(t)
	at := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if _, err := CreateWithSidecar(storage, ArchivePath(root, "svc", at), Meta{Service: "svc", Release: "v1.2.3"}); err != nil {
		t.Fatal(err)
	}
	if err := Create(storage, ArchivePath(root, "svc", at.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	as, err := List(root, "svc")
	if err != nil || len(as) != 2 {
		t.Fatalf("%+v, %v", as, err)
	}
	if as[0].Release != "" || as[1].Release != "v1.2.3" {
		t.Errorf("releases %q, %q; want none for the archive without a sidecar, then v1.2.3", as[0].Release, as[1].Release)
	}
}
