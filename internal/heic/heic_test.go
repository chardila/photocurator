//go:build !noheic && cgo

package heic

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Uses ImageMagick to write an AVIF (also decoded by libheif) so the test
// needs no committed binary fixture. Skipped when magick is missing.
func TestDecodeViaLibheif(t *testing.T) {
	if _, err := exec.LookPath("magick"); err != nil {
		t.Skip("magick not installed")
	}
	p := filepath.Join(t.TempDir(), "t.avif")
	if out, err := exec.Command("magick", "-size", "64x32", "gradient:red-blue", p).CombinedOutput(); err != nil {
		t.Skipf("cannot create fixture: %v %s", err, out)
	}
	img, _, err := Decode(p)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 64 || b.Dy() != 32 {
		t.Fatalf("wrong size %v", b)
	}
}

// Optional: PHOTOCURATOR_TEST_HEIC=/path/to/real.heic
func TestDecodeRealHEIC(t *testing.T) {
	p := os.Getenv("PHOTOCURATOR_TEST_HEIC")
	if p == "" {
		t.Skip("set PHOTOCURATOR_TEST_HEIC to a real file")
	}
	img, exif, err := Decode(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%v, exif bytes: %d", img.Bounds(), len(exif))
	if len(exif) == 0 {
		t.Error("expected an EXIF block")
	}
}
