package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"photocurator/internal/cache"
	"photocurator/internal/scan"
)

var version = "dev" // set at release time with -ldflags "-X main.version=..."

func main() {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		runServe(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "analyze" {
		runAnalyze(os.Args[2:])
		return
	}
	if len(os.Args) < 2 || os.Args[1] != "scan" {
		if len(os.Args) > 1 && os.Args[1] == "version" {
			fmt.Println(version)
			return
		}
		fmt.Fprintln(os.Stderr, "usage: photocurator scan [-cache file] [-workers n] <dir>\n       photocurator serve [-addr host:port] <dir>\n       photocurator analyze [-gap s] [-dist bits] [-show n] <dir>\n       photocurator version")
		os.Exit(2)
	}
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	cachePath := fs.String("cache", "", "cache file (default: <user cache dir>/photocurator/scan.db)")
	workers := fs.Int("workers", 0, "worker count (default: one per CPU)")
	fs.Parse(os.Args[2:])
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "scan needs exactly one directory")
		os.Exit(2)
	}
	if *cachePath == "" {
		d, err := os.UserCacheDir()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		*cachePath = filepath.Join(d, "photocurator", "scan.db")
	}
	if err := os.MkdirAll(filepath.Dir(*cachePath), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	c, err := cache.Open(*cachePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cache:", err)
		os.Exit(1)
	}
	defer c.Close()

	t0 := time.Now()
	r, err := scan.Run(fs.Arg(0), c, *workers)
	if err != nil {
		fmt.Fprintln(os.Stderr, "scan:", err)
		os.Exit(1)
	}
	fmt.Printf("%d files in %.1fs (%d from cache, %d read, %d errors)\n",
		r.Total, time.Since(t0).Seconds(), r.Cached, r.Read, r.Errors)
	kinds := make([]string, 0, len(r.ByKind))
	for k := range r.ByKind {
		kinds = append(kinds, k)
	}
	sort.Slice(kinds, func(i, j int) bool { return r.ByKind[kinds[i]] > r.ByKind[kinds[j]] })
	for _, k := range kinds {
		fmt.Printf("  %-8s %d\n", k, r.ByKind[k])
	}
	fmt.Printf("extension does not match contents: %d files\n", len(r.Mislabeled))
}
