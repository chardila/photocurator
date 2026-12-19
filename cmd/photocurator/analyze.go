package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"time"

	"photocurator/internal/analyze"
	"photocurator/internal/cache"
	"photocurator/internal/group"
	"photocurator/internal/heic"
	"photocurator/internal/scan"
)

func runAnalyze(args []string) {
	fs := flag.NewFlagSet("analyze", flag.ExitOnError)
	cachePath := fs.String("cache", "", "cache file (default: <user cache dir>/photocurator/scan.db)")
	workers := fs.Int("workers", 0, "worker count (default: one per CPU)")
	gap := fs.Int64("gap", 3, "max seconds between consecutive frames of a burst")
	dist := fs.Int("dist", 10, "max hash distance (bits, 0-64) from the first frame of a group")
	show := fs.Int("show", 5, "how many groups to print")
	fs.Parse(args)
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "analyze needs exactly one directory")
		os.Exit(2)
	}
	root, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		fatal(err)
	}
	if *cachePath == "" {
		d, err := os.UserCacheDir()
		if err != nil {
			fatal(err)
		}
		*cachePath = filepath.Join(d, "photocurator", "scan.db")
	}
	fatal(os.MkdirAll(filepath.Dir(*cachePath), 0o755))
	c, err := cache.Open(*cachePath)
	fatal(err)
	defer c.Close()
	n := *workers
	if n <= 0 {
		n = runtime.NumCPU()
	}

	t0 := time.Now()
	r, err := scan.Run(root, c, n)
	fatal(err)
	fmt.Printf("scan: %d files in %.1fs\n", r.Total, time.Since(t0).Seconds())

	fatal(measure(root, c, n))

	ms, err := c.MetricsUnder(root + string(filepath.Separator))
	fatal(err)
	if len(ms) == 0 {
		return
	}
	sh := make([]float64, len(ms))
	for i, m := range ms {
		sh[i] = m.Sharp
	}
	sort.Float64s(sh)
	pc := func(p int) float64 { return sh[(len(sh)-1)*p/100] }
	fmt.Printf("sharpness p5=%.0f p25=%.0f median=%.0f p75=%.0f p95=%.0f (relative scale, no fixed threshold yet)\n",
		pc(5), pc(25), pc(50), pc(75), pc(95))

	gs := group.Bursts(ms, *gap, *dist)
	inGroups, discard := 0, 0
	for _, g := range gs {
		inGroups += len(g.Members)
		discard += len(g.Members) - 1
	}
	fmt.Printf("groups: %d bursts/near-duplicates covering %d photos (%d would remain if only the sharpest of each is kept)\n",
		len(gs), inGroups, len(gs))
	sort.Slice(gs, func(i, j int) bool { return len(gs[i].Members) > len(gs[j].Members) })
	for i, g := range gs {
		if i >= *show {
			break
		}
		fmt.Printf("\ngroup of %d, starting %s\n", len(g.Members), time.Unix(g.Members[0].Taken, 0).Format("2006-01-02 15:04:05"))
		for j, m := range g.Members {
			if len(g.Members) > 6 && j >= 3 && j < len(g.Members)-2 && j != g.Best {
				if j == 3 {
					fmt.Printf("    ... %d more\n", len(g.Members)-5)
				}
				continue
			}
			mark := " "
			if j == g.Best {
				mark = "*"
			}
			fmt.Printf("  %s sharp=%7.0f  %s\n", mark, m.Sharp, m.Path)
		}
	}
}

func fatal(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// measure analyzes every JPEG under root that has no up-to-date metrics.
func measure(root string, c *cache.Cache, n int) error {
	pending, err := c.Pending("jpeg", root+string(filepath.Separator))
	if err != nil {
		return err
	}
	hp, err := c.Pending("heic", root+string(filepath.Separator))
	if err != nil {
		return err
	}
	if heic.Supported {
		pending = append(pending, hp...)
	} else if len(hp) > 0 {
		fmt.Printf("warning: %d HEIC files skipped: this build has no HEIC support (use the _heic release or build with libheif)\n", len(hp))
	}
	rp, err := c.Pending("raw", root+string(filepath.Separator))
	if err != nil {
		return err
	}
	pending = append(pending, rp...)
	t1 := time.Now()
	if len(pending) > 0 {
		jobs := make(chan cache.Entry)
		var mu sync.Mutex
		var rows []cache.MetricsRow
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for e := range jobs {
					m, err := analyze.File(e.Path)
					m.Failed = err != nil
					mu.Lock()
					rows = append(rows, cache.MetricsRow{Entry: e, Metrics: m})
					mu.Unlock()
				}
			}()
		}
		for _, e := range pending {
			jobs <- e
		}
		close(jobs)
		wg.Wait()
		if err := c.SaveMetrics(rows); err != nil {
			return err
		}
	}
	fmt.Printf("analyze: %d photos measured in %.1fs (rest were cached)\n", len(pending), time.Since(t1).Seconds())
	return nil
}
