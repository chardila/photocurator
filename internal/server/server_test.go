package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"photocurator/internal/cache"
	"photocurator/internal/scan"
)

func writeJPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var b bytes.Buffer
	jpeg.Encode(&b, img, nil)
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (*Server, string, *cache.Cache) {
	root := t.TempDir()
	c, err := cache.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	var rows []cache.MetricsRow
	for i, name := range []string{"2020/a.jpg", "2020/b.jpg", "2020/c.jpg"} {
		p := filepath.Join(root, filepath.FromSlash(name))
		writeJPEG(t, p, 400, 300)
		rows = append(rows, cache.MetricsRow{
			Entry:   cache.Entry{Path: p, Size: 1, MTime: 1, Kind: "jpeg"},
			Metrics: cache.Metrics{Path: p, Taken: int64(1000 + i), W: 400, H: 300, Sharp: float64(10 * (i + 1)), Hash: 0},
		})
	}
	if err := c.SaveMetrics(rows); err != nil {
		t.Fatal(err)
	}
	s, err := New(root, c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s, root, c
}

func do(s *Server, method, url, body string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, strings.NewReader(body))
	r.Host = "127.0.0.1:5015"
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func TestGuard(t *testing.T) {
	s, _, _ := setup(t)
	r := httptest.NewRequest("GET", "/api/groups", nil)
	r.Host = "evil.example:5015"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("foreign Host should be 403, got %d", w.Code)
	}
	if w := do(s, "POST", "/api/quarantine", `{"paths":[]}`, nil); w.Code != 403 {
		t.Fatalf("POST without custom header should be 403, got %d", w.Code)
	}
}

func TestGroupsAndThumb(t *testing.T) {
	s, _, _ := setup(t)
	w := do(s, "GET", "/api/groups?gap=3&dist=10", "", nil)
	var d struct {
		Total  int
		Groups []struct {
			Best    int
			Members []struct{ Rel string }
		}
	}
	json.Unmarshal(w.Body.Bytes(), &d)
	if d.Total != 1 || len(d.Groups[0].Members) != 3 || d.Groups[0].Best != 2 {
		t.Fatalf("unexpected groups: %s", w.Body.String())
	}
	w = do(s, "GET", "/thumb?p=2020/a.jpg", "", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumb failed: %d", w.Code)
	}
	img, err := jpeg.Decode(w.Body)
	if err != nil || img.Bounds().Dx() != 320 || img.Bounds().Dy() != 240 {
		t.Fatalf("thumb should be 320x240, got %v %v", img.Bounds(), err)
	}
	for _, bad := range []string{"../../etc/passwd", "/etc/passwd", "2020/missing.jpg"} {
		if w := do(s, "GET", "/full?p="+bad, "", nil); w.Code != 404 {
			t.Errorf("%q should be 404, got %d", bad, w.Code)
		}
	}
}

func TestQuarantine(t *testing.T) {
	s, root, c := setup(t)
	h := map[string]string{"X-PhotoCurator": "1"}
	body := `{"paths":["2020/a.jpg","../outside.jpg","2020/nope.jpg"]}`
	w := do(s, "POST", "/api/quarantine", body, h)
	var d struct{ Moved, Failed []string }
	json.Unmarshal(w.Body.Bytes(), &d)
	if len(d.Moved) != 1 || d.Moved[0] != "2020/a.jpg" || len(d.Failed) != 2 {
		t.Fatalf("unexpected result: %s", w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "2020", "a.jpg")); !os.IsNotExist(err) {
		t.Fatal("original should be gone")
	}
	if _, err := os.Stat(filepath.Join(root, scan.QuarantineDir, "2020", "a.jpg")); err != nil {
		t.Fatal("file should be in quarantine:", err)
	}
	ms, _ := c.MetricsUnder(root + string(filepath.Separator))
	if len(ms) != 2 {
		t.Fatalf("cache should forget moved file, have %d", len(ms))
	}
	// a re-scan must not pick quarantined files up again
	r, err := scan.Run(root, c, 2)
	if err != nil || r.Total != 2 {
		t.Fatalf("scan should ignore quarantine: %+v %v", r, err)
	}
	if w := do(s, "GET", "/thumb?p=2020/a.jpg", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("moved file should 404, got %d", w.Code)
	}
}
