// Package server is the local review UI: groups of burst frames with
// thumbnails, and a "move to quarantine" action. It never deletes files.
package server

import (
	"bytes"
	"crypto/sha1"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"photocurator/internal/cache"
	"photocurator/internal/group"
	"photocurator/internal/scan"
	"photocurator/internal/sniff"
	"photocurator/internal/thumb"
)

//go:embed index.html
var indexHTML []byte

type Server struct {
	root     string
	c        *cache.Cache
	thumbDir string
	sem      chan struct{}

	mu      sync.Mutex
	metrics map[string]cache.Metrics // keyed by relative path
}

func New(root string, c *cache.Cache, thumbDir string) (*Server, error) {
	if err := os.MkdirAll(thumbDir, 0o755); err != nil {
		return nil, err
	}
	s := &Server{root: root, c: c, thumbDir: thumbDir, sem: make(chan struct{}, runtime.NumCPU())}
	return s, s.refresh()
}

func (s *Server) refresh() error {
	ms, err := s.c.MetricsUnder(s.root + string(filepath.Separator))
	if err != nil {
		return err
	}
	m := make(map[string]cache.Metrics, len(ms))
	for _, x := range ms {
		rel, err := filepath.Rel(s.root, x.Path)
		if err != nil {
			continue
		}
		m[filepath.ToSlash(rel)] = x
	}
	s.mu.Lock()
	s.metrics = m
	s.mu.Unlock()
	return nil
}

func (s *Server) lookup(rel string) (cache.Metrics, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.metrics[rel]
	return m, ok
}

// Handler guards every request: Host must be loopback (blocks DNS rebinding)
// and POSTs need a custom header (blocks cross-site form posts).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexHTML)
	})
	mux.HandleFunc("/api/groups", s.groups)
	mux.HandleFunc("/api/quarantine", s.quarantine)
	mux.HandleFunc("/thumb", s.thumb)
	mux.HandleFunc("/full", s.full)
	return guard(mux)
}

func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if i := strings.LastIndex(host, ":"); i >= 0 {
			host = host[:i]
		}
		if host != "127.0.0.1" && host != "localhost" && host != "[::1]" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("X-PhotoCurator") != "1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

type member struct {
	Rel   string  `json:"rel"`
	Sharp float64 `json:"sharp"`
	W     int     `json:"w"`
	H     int     `json:"h"`
}
type groupJSON struct {
	Start   int64    `json:"start"`
	Best    int      `json:"best"`
	Members []member `json:"members"`
}

func intParam(r *http.Request, k string, def, min, max int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(k))
	if err != nil || v < min || v > max {
		return def
	}
	return v
}

func (s *Server) groups(w http.ResponseWriter, r *http.Request) {
	gap := intParam(r, "gap", 3, 0, 3600)
	dist := intParam(r, "dist", 10, 0, 64)
	offset := intParam(r, "offset", 0, 0, 1<<30)
	limit := intParam(r, "limit", 20, 1, 100)
	s.mu.Lock()
	ms := make([]cache.Metrics, 0, len(s.metrics))
	for _, m := range s.metrics {
		ms = append(ms, m)
	}
	s.mu.Unlock()
	gs := group.Bursts(ms, int64(gap), dist)
	if r.URL.Query().Get("sort") == "time" {
		sort.Slice(gs, func(i, j int) bool { return gs[i].Members[0].Taken < gs[j].Members[0].Taken })
	} else {
		sort.Slice(gs, func(i, j int) bool {
			if len(gs[i].Members) != len(gs[j].Members) {
				return len(gs[i].Members) > len(gs[j].Members)
			}
			return gs[i].Members[0].Taken < gs[j].Members[0].Taken
		})
	}
	total := len(gs)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	out := make([]groupJSON, 0, end-offset)
	for _, g := range gs[offset:end] {
		gj := groupJSON{Start: g.Members[0].Taken, Best: g.Best}
		for _, m := range g.Members {
			rel, _ := filepath.Rel(s.root, m.Path)
			gj.Members = append(gj.Members, member{filepath.ToSlash(rel), m.Sharp, m.W, m.H})
		}
		out = append(out, gj)
	}
	writeJSON(w, map[string]any{"total": total, "groups": out})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func (s *Server) abs(r *http.Request) (string, bool) {
	rel := r.URL.Query().Get("p")
	m, ok := s.lookup(rel)
	return m.Path, ok
}

func (s *Server) full(w http.ResponseWriter, r *http.Request) {
	p, ok := s.abs(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// Browsers cannot display HEIC, and RAW needs its orientation applied:
	// serve a cached JPEG transcode instead.
	// The original is never modified.
	if k, err := sniff.File(p); err == nil && (k == sniff.HEIC || k == sniff.RAW) {
		s.cachedJPEG(w, r, p, 2400)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeFile(w, r, p)
}

func (s *Server) thumb(w http.ResponseWriter, r *http.Request) {
	p, ok := s.abs(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.cachedJPEG(w, r, p, 320)
}

// cachedJPEG serves a JPEG of p scaled to max px, generating it once on disk.
func (s *Server) cachedJPEG(w http.ResponseWriter, r *http.Request, p string, max int) {
	st, err := os.Stat(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	key := fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("%s|%d|%d|%d", p, st.Size(), st.ModTime().UnixNano(), max))))
	cached := filepath.Join(s.thumbDir, key+".jpg")
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	if _, err := os.Stat(cached); err == nil {
		http.ServeFile(w, r, cached)
		return
	}
	s.sem <- struct{}{}
	defer func() { <-s.sem }()
	var buf bytes.Buffer
	if err := thumb.Make(p, max, &buf); err != nil {
		http.Error(w, "cannot decode", http.StatusUnprocessableEntity)
		return
	}
	tmp := cached + ".tmp"
	if os.WriteFile(tmp, buf.Bytes(), 0o644) == nil {
		os.Rename(tmp, cached)
	}
	w.Write(buf.Bytes())
}

// quarantine moves the given photos into <root>/.photocurator-quarantine,
// keeping their relative folders. It refuses anything not in the cache and
// never overwrites an existing file.
func (s *Server) quarantine(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	var moved, failed []string
	var forget []string
	for _, rel := range req.Paths {
		m, ok := s.lookup(rel)
		if !ok {
			failed = append(failed, rel)
			continue
		}
		dst := filepath.Join(s.root, scan.QuarantineDir, filepath.FromSlash(rel))
		if _, err := os.Lstat(dst); err == nil {
			failed = append(failed, rel)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil || os.Rename(m.Path, dst) != nil {
			failed = append(failed, rel)
			continue
		}
		moved = append(moved, rel)
		forget = append(forget, m.Path)
	}
	if err := s.c.Forget(forget); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.refresh()
	writeJSON(w, map[string]any{"moved": moved, "failed": failed})
}
