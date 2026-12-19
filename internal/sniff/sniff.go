// Package sniff detects a file's real format from its leading bytes,
// ignoring the extension (some ".heic" files are really JPEGs).
package sniff

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
)

var rawExt = map[string]bool{
	".cr2": true, ".cr3": true, ".nef": true, ".nrw": true, ".arw": true, ".dng": true,
	".raf": true, ".orf": true, ".rw2": true, ".pef": true, ".srw": true,
}

// IsRawExt reports whether ext (lower-case, with dot) is a camera RAW extension.
func IsRawExt(ext string) bool { return rawExt[ext] }

type Kind string

const (
	JPEG    Kind = "jpeg"
	HEIC    Kind = "heic"
	PNG     Kind = "png"
	GIF     Kind = "gif"
	TIFF    Kind = "tiff" // plain TIFF; TIFF-based RAW is reported as RAW by File
	RAW     Kind = "raw"  // camera RAW (CR2, CR3, NEF, ARW, DNG, RAF, ...)
	WebP    Kind = "webp"
	Video   Kind = "video"
	Unknown Kind = "unknown"
)

// Detect classifies the header bytes of a file.
func Detect(b []byte) Kind {
	switch {
	case bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		return JPEG
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return PNG
	case bytes.HasPrefix(b, []byte("FUJIFILMCCD-RAW")):
		return RAW
	case bytes.HasPrefix(b, []byte("GIF8")):
		return GIF
	case bytes.HasPrefix(b, []byte("II*\x00")), bytes.HasPrefix(b, []byte("MM\x00*")):
		return TIFF
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return WebP
	case len(b) >= 12 && bytes.Equal(b[4:8], []byte("ftyp")):
		switch string(b[8:12]) {
		case "heic", "heix", "hevc", "hevx", "heim", "heis", "mif1", "msf1":
			return HEIC
		}
		if string(b[8:12]) == "crx " {
			return RAW // Canon CR3
		}
		return Video // mp4, mov (qt), 3gp...
	}
	return Unknown
}

// File reads the first bytes of path and classifies them.
func File(path string) (Kind, error) {
	f, err := os.Open(path)
	if err != nil {
		return Unknown, err
	}
	defer f.Close()
	buf := make([]byte, 16)
	n, _ := f.Read(buf)
	k := Detect(buf[:n])
	// RAW from most makers is a TIFF container: only the extension tells it
	// apart from a plain TIFF. RW2 has its own magic but the same rule works.
	if (k == TIFF || k == Unknown) && rawExt[strings.ToLower(filepath.Ext(path))] {
		return RAW, nil
	}
	return k, nil
}
