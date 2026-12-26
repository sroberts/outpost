package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const sidecarExt = ".json"

// Sidecar is what Outpost writes beside each archive, as <timestamp>.json
// (docs/design/backup.md, "Format and metadata"): what made the archive and
// what it should read back as. It sits beside the archive rather than inside
// it, so the archive stays exactly the app's storage.
type Sidecar struct {
	// Outpost is the release of Outpost that made the archive.
	Outpost string `json:"outpost"`
	Service string `json:"service"`
	// Release and Source are the manifest's: where `outpost add` got the
	// app's binary. Empty for an app added from a local binary.
	Release string `json:"release,omitempty"`
	Source  string `json:"source,omitempty"`
	// BinarySHA256 and ManifestSHA256 identify the app as it was, so a
	// restore can tell when it is putting data back under a different one.
	// Empty when either couldn't be read; the backup doesn't depend on them.
	BinarySHA256   string `json:"binary_sha256,omitempty"`
	ManifestSHA256 string `json:"manifest_sha256,omitempty"`
	// ArchiveSHA256, Size and Files are the archive as it read back after
	// writing: the checksum of the file, its length, and the regular files
	// in it.
	ArchiveSHA256 string    `json:"archive_sha256"`
	Size          int64     `json:"size"`
	Files         int       `json:"files"`
	Created       time.Time `json:"created"`
}

// Meta is what the caller knows about the app that the archive can't say.
type Meta struct {
	Outpost        string
	Service        string
	Release        string
	Source         string
	BinarySHA256   string
	ManifestSHA256 string
	Created        time.Time
}

// SidecarPath is where an archive's sidecar lives: beside it, with .json in
// place of .tar.gz.
func SidecarPath(archivePath string) string {
	return strings.TrimSuffix(archivePath, archiveExt) + sidecarExt
}

// Sum is what an archive reads back as.
type Sum struct {
	SHA256 string
	Size   int64
	Files  int
}

// Check reads an archive back in full, through gzip and tar, and reports its
// checksum, length and regular-file count. An archive that can't be read to
// the end is an error: that is what a damaged one looks like.
func Check(path string) (Sum, error) {
	f, err := os.Open(path)
	if err != nil {
		return Sum{}, fmt.Errorf("open archive: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	counted := &countingReader{r: io.TeeReader(f, h)}
	gz, err := gzip.NewReader(counted)
	if err != nil {
		return Sum{}, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	tr := tar.NewReader(gz)
	files := 0
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Sum{}, fmt.Errorf("read %s: %w", filepath.Base(path), err)
		}
		if _, err := io.Copy(io.Discard, tr); err != nil {
			return Sum{}, fmt.Errorf("read %s in %s: %w", header.Name, filepath.Base(path), err)
		}
		if header.Typeflag == tar.TypeReg {
			files++
		}
	}
	// Reading gzip to its end checks its trailing checksum; anything after
	// that still belongs to the file, so it goes into ours too.
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return Sum{}, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if err := gz.Close(); err != nil {
		return Sum{}, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if _, err := io.Copy(io.Discard, counted); err != nil {
		return Sum{}, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return Sum{SHA256: hex.EncodeToString(h.Sum(nil)), Size: counted.n, Files: files}, nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// CreateWithSidecar writes storageDir to destPath as Create does, reads it
// back, and writes its sidecar. Nothing appears at destPath unless the archive
// read back in full and its sidecar is in place, so every archive this makes
// has one.
func CreateWithSidecar(storageDir, destPath string, meta Meta) (Sidecar, error) {
	var sc Sidecar
	err := create(storageDir, destPath, func(tmpPath string) error {
		sum, err := Check(tmpPath)
		if err != nil {
			return fmt.Errorf("the archive didn't read back: %w", err)
		}
		sc = Sidecar{
			Outpost:        meta.Outpost,
			Service:        meta.Service,
			Release:        meta.Release,
			Source:         meta.Source,
			BinarySHA256:   meta.BinarySHA256,
			ManifestSHA256: meta.ManifestSHA256,
			ArchiveSHA256:  sum.SHA256,
			Size:           sum.Size,
			Files:          sum.Files,
			Created:        meta.Created.UTC().Truncate(time.Second),
		}
		return writeSidecar(SidecarPath(destPath), sc)
	})
	if err != nil {
		return Sidecar{}, err
	}
	return sc, nil
}

func writeSidecar(path string, sc Sidecar) error {
	body, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".outpost-sidecar-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(body, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return nil
}

// ErrNoSidecar is ReadSidecar's answer for an archive made before sidecars,
// or one whose sidecar has gone. Such an archive still restores; it just
// can't be checked.
var ErrNoSidecar = errors.New("no sidecar")

// ReadSidecar reads an archive's sidecar.
func ReadSidecar(archivePath string) (Sidecar, error) {
	body, err := os.ReadFile(SidecarPath(archivePath))
	if errors.Is(err, os.ErrNotExist) {
		return Sidecar{}, ErrNoSidecar
	}
	if err != nil {
		return Sidecar{}, err
	}
	var sc Sidecar
	if err := json.Unmarshal(body, &sc); err != nil {
		return Sidecar{}, fmt.Errorf("read %s: %w", filepath.Base(SidecarPath(archivePath)), err)
	}
	return sc, nil
}

// Verdict is what Verify found.
type Verdict string

const (
	// VerdictOK: the archive reads back in full and matches its sidecar.
	VerdictOK Verdict = "ok"
	// VerdictDamaged: it doesn't read back, or doesn't match its sidecar.
	VerdictDamaged Verdict = "damaged"
	// VerdictUnchecked: it reads back, but has no sidecar to check it
	// against, as with an archive made before sidecars.
	VerdictUnchecked Verdict = "unchecked"
)

// Verified is one archive's Verify result.
type Verified struct {
	Archive Archive `json:"archive"`
	Verdict Verdict `json:"verdict"`
	// Detail says what was wrong, for a damaged or unchecked archive.
	Detail string `json:"detail,omitempty"`
}

// Verify reads an archive back and checks it against its sidecar.
func Verify(a Archive) Verified {
	out := Verified{Archive: a}
	sc, scErr := ReadSidecar(a.Path)
	sum, err := Check(a.Path)
	switch {
	case err != nil:
		out.Verdict, out.Detail = VerdictDamaged, err.Error()
	case errors.Is(scErr, ErrNoSidecar):
		out.Verdict, out.Detail = VerdictUnchecked, "it reads back, but has no sidecar file to check it against"
	case scErr != nil:
		out.Verdict, out.Detail = VerdictUnchecked, fmt.Sprintf("it reads back, but its sidecar file can't be read: %v", scErr)
	case sum.SHA256 != sc.ArchiveSHA256:
		out.Verdict, out.Detail = VerdictDamaged, "its checksum doesn't match the one recorded when it was made"
	case sum.Size != sc.Size || sum.Files != sc.Files:
		out.Verdict, out.Detail = VerdictDamaged, fmt.Sprintf("it holds %d files in %d bytes; %d in %d were recorded", sum.Files, sum.Size, sc.Files, sc.Size)
	default:
		out.Verdict = VerdictOK
	}
	return out
}

// CheckBeforeRestore refuses an archive whose checksum doesn't match its
// sidecar. An archive with no sidecar passes, with ErrNoSidecar's note for
// the caller to pass on: archives made before sidecars must still restore.
func CheckBeforeRestore(a Archive) (note string, err error) {
	v := Verify(a)
	switch v.Verdict {
	case VerdictDamaged:
		return "", fmt.Errorf("the backup of %s at %s is damaged, so it wasn't restored: %s", a.Service, a.Timestamp, v.Detail)
	case VerdictUnchecked:
		return "it couldn't be checked first: " + v.Detail, nil
	}
	return "", nil
}
