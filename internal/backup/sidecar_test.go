package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// corrupt flips one byte in the middle of a file, as disk damage would.
func corrupt(t *testing.T, path string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body[len(body)/2] ^= 0xff
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCreateWithSidecar_RecordsWhatTheArchiveReadsBackAs(t *testing.T) {
	storage := seedStorage(t)
	root := t.TempDir()
	at := time.Date(2026, 12, 22, 14, 17, 48, 500, time.UTC)
	dest := ArchivePath(root, "yarr", at)

	sc, err := CreateWithSidecar(storage, dest, Meta{Outpost: "v0.9.31", Service: "yarr", Release: "v2.97", Source: "sroberts/yarr", BinarySHA256: "abc", Created: at})
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	if sc.ArchiveSHA256 != hex.EncodeToString(sum[:]) || sc.Size != int64(len(body)) {
		t.Errorf("sidecar says %s, %d bytes; the archive is %x, %d", sc.ArchiveSHA256, sc.Size, sum, len(body))
	}
	if sc.Files != 2 {
		t.Errorf("files = %d; seedStorage has 2 regular files", sc.Files)
	}
	if !sc.Created.Equal(at.Truncate(time.Second)) || sc.Outpost != "v0.9.31" || sc.Release != "v2.97" || sc.Source != "sroberts/yarr" || sc.BinarySHA256 != "abc" {
		t.Errorf("sidecar lost what it was given: %+v", sc)
	}

	if !strings.HasSuffix(SidecarPath(dest), "2026-12-22T14-17-48.json") {
		t.Errorf("sidecar path %s", SidecarPath(dest))
	}
	read, err := ReadSidecar(dest)
	if err != nil || read != sc {
		t.Errorf("read back %+v, %v; wrote %+v", read, err, sc)
	}
	if fi, err := os.Stat(SidecarPath(dest)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("sidecar mode: %v, %v", fi, err)
	}
	// Nothing else in the directory: no temporary files left over.
	entries, _ := os.ReadDir(filepath.Dir(dest))
	if len(entries) != 2 {
		t.Errorf("%d entries beside the archive; want it and its sidecar", len(entries))
	}

	if v := Verify(Archive{Service: "yarr", Path: dest}); v.Verdict != VerdictOK {
		t.Errorf("a fresh archive verified as %s: %s", v.Verdict, v.Detail)
	}
}

func TestCreateWithSidecar_AFailedBackupLeavesNothing(t *testing.T) {
	root := t.TempDir()
	dest := ArchivePath(root, "svc", time.Now())
	if _, err := CreateWithSidecar(filepath.Join(t.TempDir(), "missing"), dest, Meta{Service: "svc"}); err == nil {
		t.Fatal("backing up a missing directory succeeded")
	}
	for _, p := range []string{dest, SidecarPath(dest)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%s left behind (stat: %v)", p, err)
		}
	}
}

func TestVerify_FindsADamagedArchive(t *testing.T) {
	storage := seedStorage(t)
	dest := ArchivePath(t.TempDir(), "svc", time.Now())
	if _, err := CreateWithSidecar(storage, dest, Meta{Service: "svc"}); err != nil {
		t.Fatal(err)
	}
	corrupt(t, dest)

	v := Verify(Archive{Service: "svc", Path: dest})
	if v.Verdict != VerdictDamaged || v.Detail == "" {
		t.Errorf("a corrupted archive verified as %s (%q)", v.Verdict, v.Detail)
	}
	if _, err := CheckBeforeRestore(Archive{Service: "svc", Path: dest}); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("restore check passed a damaged archive: %v", err)
	}
}

// An archive that still unpacks but isn't the one that was written, such as
// one replaced by hand, fails on its checksum.
func TestVerify_FindsAnArchiveThatIsntTheOneRecorded(t *testing.T) {
	root := t.TempDir()
	dest := ArchivePath(root, "svc", time.Now())
	if _, err := CreateWithSidecar(seedStorage(t), dest, Meta{Service: "svc"}); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other.tar.gz")
	storage := t.TempDir()
	mustWrite(t, filepath.Join(storage, "a"), "different")
	if err := Create(storage, other); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, dest); err != nil {
		t.Fatal(err)
	}
	if v := Verify(Archive{Service: "svc", Path: dest}); v.Verdict != VerdictDamaged || !strings.Contains(v.Detail, "checksum") {
		t.Errorf("a swapped archive verified as %s (%q)", v.Verdict, v.Detail)
	}
}

func TestVerify_TruncatedArchive(t *testing.T) {
	dest := ArchivePath(t.TempDir(), "svc", time.Now())
	if _, err := CreateWithSidecar(seedStorage(t), dest, Meta{Service: "svc"}); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(dest)
	if err := os.Truncate(dest, fi.Size()/2); err != nil {
		t.Fatal(err)
	}
	if v := Verify(Archive{Service: "svc", Path: dest}); v.Verdict != VerdictDamaged {
		t.Errorf("a truncated archive verified as %s", v.Verdict)
	}
}

// Archives made before sidecars still restore, with a note, and verify as
// unchecked unless they can't be read at all.
func TestVerify_AnArchiveWithNoSidecar(t *testing.T) {
	dest := ArchivePath(t.TempDir(), "svc", time.Now())
	if err := Create(seedStorage(t), dest); err != nil {
		t.Fatal(err)
	}
	if v := Verify(Archive{Service: "svc", Path: dest}); v.Verdict != VerdictUnchecked {
		t.Errorf("an archive with no sidecar verified as %s", v.Verdict)
	}
	note, err := CheckBeforeRestore(Archive{Service: "svc", Path: dest})
	if err != nil || note == "" {
		t.Errorf("restore check: note %q, err %v; want a note and no error", note, err)
	}

	corrupt(t, dest)
	if v := Verify(Archive{Service: "svc", Path: dest}); v.Verdict != VerdictDamaged {
		t.Errorf("an unreadable archive with no sidecar verified as %s", v.Verdict)
	}
}

func TestPrune_RemovesTheSidecarsOfWhatItRemoves(t *testing.T) {
	root := t.TempDir()
	storage := seedStorage(t)
	start := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	var paths []string
	for i := range 3 {
		p := ArchivePath(root, "svc", start.AddDate(0, 0, i))
		if _, err := CreateWithSidecar(storage, p, Meta{Service: "svc"}); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	if _, err := Prune(root, "svc", Policy{Last: 1}, false); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths[:2] {
		if _, err := os.Stat(SidecarPath(p)); !os.IsNotExist(err) {
			t.Errorf("the sidecar of pruned %s is still there", filepath.Base(p))
		}
	}
	if _, err := ReadSidecar(paths[2]); err != nil {
		t.Errorf("the kept archive lost its sidecar: %v", err)
	}
}
