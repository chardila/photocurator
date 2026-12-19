package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"

	"photocurator/internal/cache"
	"photocurator/internal/scan"
	"photocurator/internal/server"
)

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cachePath := fs.String("cache", "", "cache file (default: <user cache dir>/photocurator/scan.db)")
	addr := fs.String("addr", "127.0.0.1:5015", "listen address (loopback only)")
	fs.Parse(args)
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "serve needs exactly one directory")
		os.Exit(2)
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || (host != "127.0.0.1" && host != "localhost" && host != "::1") {
		fatal(fmt.Errorf("refusing to listen on %q: only loopback addresses are allowed", *addr))
	}
	root, err := filepath.Abs(fs.Arg(0))
	fatal(err)
	cdir, err := os.UserCacheDir()
	fatal(err)
	cdir = filepath.Join(cdir, "photocurator")
	if *cachePath == "" {
		*cachePath = filepath.Join(cdir, "scan.db")
	}
	fatal(os.MkdirAll(filepath.Dir(*cachePath), 0o755))
	c, err := cache.Open(*cachePath)
	fatal(err)
	defer c.Close()

	// Soft cap on the Go heap so transient image buffers are collected
	// promptly. libheif's own memory is outside this and is bounded by the
	// decode limits in internal/heic.
	debug.SetMemoryLimit(512 << 20)

	n := runtime.NumCPU()
	r, err := scan.Run(root, c, n)
	fatal(err)
	fmt.Printf("scan: %d files\n", r.Total)
	fatal(measure(root, c, n))

	s, err := server.New(root, c, filepath.Join(cdir, "thumbs"))
	fatal(err)
	fmt.Printf("Photo Curator listening on http://%s  (Ctrl-C to stop)\n", *addr)
	fatal(http.ListenAndServe(*addr, s.Handler()))
}
