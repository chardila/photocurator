package analyze

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"photocurator/internal/cache"
	"photocurator/internal/scan"
	"photocurator/internal/thumb"
)

// A RAW-like file (junk + embedded JPEG, ".nef") must flow through scan ->
// analyze -> thumbnail like any other photo.
func TestRAWEndToEnd(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 7), uint8(y * 5), uint8(x ^ y), 255})
		}
	}
	var j bytes.Buffer
	jpeg.Encode(&j, img, nil)
	root := t.TempDir()
	p := filepath.Join(root, "shot.NEF")
	os.WriteFile(p, append(bytes.Repeat([]byte{1, 2, 3}, 50), j.Bytes()...), 0o644)
	os.WriteFile(filepath.Join(root, "scan.tif"), []byte("II*\x00\x08\x00\x00\x00"), 0o644)

	c, err := cache.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	r, err := scan.Run(root, c, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.ByKind["raw"] != 1 || r.ByKind["tiff"] != 1 || len(r.Mislabeled) != 0 {
		t.Fatalf("kinds wrong: %+v", r)
	}
	m, err := File(p)
	if err != nil {
		t.Fatal(err)
	}
	if m.W != 200 || m.H != 100 || m.Sharp <= 0 || m.Hash == 0 {
		t.Fatalf("metrics wrong: %+v", m)
	}
	var out bytes.Buffer
	if err := thumb.Make(p, 64, &out); err != nil {
		t.Fatal(err)
	}
	th, err := jpeg.Decode(&out)
	if err != nil || th.Bounds().Dx() != 64 || th.Bounds().Dy() != 32 {
		t.Fatalf("thumb wrong: %v %v", th.Bounds(), err)
	}
}
