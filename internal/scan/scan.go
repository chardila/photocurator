// Package scan walks a directory tree recursively and classifies every
// file by its real format, using a worker pool and a persistent cache.
package scan

import (
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"photocurator/internal/cache"
	"photocurator/internal/sniff"
)

type Result struct {
	Total, Cached, Read int
	ByKind              map[string]int
	Mislabeled          []string // extension says one thing, bytes say another
	Errors              int
}

// mediaExt lists extensions worth looking at; everything else is skipped.
var mediaExt = map[string]bool{
	".jpg": true, ".jpeg": true, ".heic": true, ".heif": true, ".hif": true,
	".png": true, ".gif": true, ".webp": true, ".tif": true, ".tiff": true,
	".cr2": true, ".cr3": true, ".nef": true, ".arw": true, ".dng": true,
	".raf": true, ".orf": true, ".rw2": true, ".pef": true, ".nrw": true, ".srw": true, ".mov": true, ".mp4": true, ".m4v": true,
}

func expectedKind(ext string) sniff.Kind {
	switch ext {
	case ".jpg", ".jpeg":
		return sniff.JPEG
	case ".heic", ".heif", ".hif":
		return sniff.HEIC
	case ".png":
		return sniff.PNG
	case ".gif":
		return sniff.GIF
	case ".webp":
		return sniff.WebP
	case ".mov", ".mp4", ".m4v":
		return sniff.Video
	}
	if sniff.IsRawExt(ext) {
		return sniff.RAW
	}
	return sniff.TIFF
}

// QuarantineDir is where rejected photos are moved; scans never look inside it.
const QuarantineDir = ".photocurator-quarantine"

type job struct {
	path  string
	size  int64
	mtime int64
}

// Run scans root. c may be nil (no caching). workers<=0 means one per CPU.
func Run(root string, c *cache.Cache, workers int) (*Result, error) {
	if workers <= 0 {
		workers = runtime.NumCPU()
	}
	known := map[string]cache.Entry{}
	if c != nil {
		var err error
		if known, err = c.Load(); err != nil {
			return nil, err
		}
	}

	res := &Result{ByKind: map[string]int{}}
	var mu sync.Mutex
	var fresh []cache.Entry
	record := func(path, kind string, cached bool) {
		mu.Lock()
		defer mu.Unlock()
		res.Total++
		res.ByKind[kind]++
		if cached {
			res.Cached++
		} else {
			res.Read++
		}
		ext := strings.ToLower(filepath.Ext(path))
		if kind != string(sniff.Unknown) && kind != string(expectedKind(ext)) {
			res.Mislabeled = append(res.Mislabeled, path)
		}
	}

	jobs := make(chan job, 256)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				k, err := sniff.File(j.path)
				if err != nil {
					mu.Lock()
					res.Errors++
					mu.Unlock()
					continue
				}
				mu.Lock()
				fresh = append(fresh, cache.Entry{Path: j.path, Size: j.size, MTime: j.mtime, Kind: string(k)})
				mu.Unlock()
				record(j.path, string(k), false)
			}
		}()
	}

	walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			mu.Lock()
			res.Errors++
			mu.Unlock()
			return nil // keep going past unreadable entries
		}
		if d.IsDir() {
			if d.Name() == QuarantineDir {
				return filepath.SkipDir
			}
			return nil
		}
		if !mediaExt[strings.ToLower(filepath.Ext(p))] {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			mu.Lock()
			res.Errors++
			mu.Unlock()
			return nil
		}
		if e, ok := known[p]; ok && e.Size == info.Size() && e.MTime == info.ModTime().UnixNano() {
			record(p, e.Kind, true)
			return nil
		}
		jobs <- job{p, info.Size(), info.ModTime().UnixNano()}
		return nil
	})
	close(jobs)
	wg.Wait()
	if walkErr != nil {
		return nil, walkErr
	}
	if c != nil {
		if err := c.Save(fresh); err != nil {
			return nil, err
		}
	}
	return res, nil
}
