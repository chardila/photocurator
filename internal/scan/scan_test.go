package scan

import (
	"os"
	"path/filepath"
	"testing"

	"photocurator/internal/cache"
)

func TestScanRecursiveCacheAndMislabel(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0, 0, 0, 0, 0}
	heic := []byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00")
	os.WriteFile(filepath.Join(root, "a", "b", "real.heic"), heic, 0o644)
	os.WriteFile(filepath.Join(root, "a", "fake.heic"), jpeg, 0o644) // JPEG disguised as HEIC
	os.WriteFile(filepath.Join(root, "x.jpg"), jpeg, 0o644)
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("skip me"), 0o644)

	c, err := cache.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	r1, err := Run(root, c, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Total != 3 || r1.Read != 3 || r1.ByKind["heic"] != 1 || r1.ByKind["jpeg"] != 2 {
		t.Fatalf("first scan wrong: %+v", r1)
	}
	if len(r1.Mislabeled) != 1 || filepath.Base(r1.Mislabeled[0]) != "fake.heic" {
		t.Fatalf("mislabeled wrong: %v", r1.Mislabeled)
	}
	r2, _ := Run(root, c, 2)
	if r2.Cached != 3 || r2.Read != 0 {
		t.Fatalf("second scan should be fully cached: %+v", r2)
	}
}
