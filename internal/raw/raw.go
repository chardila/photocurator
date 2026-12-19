// Package raw pulls the embedded JPEG preview out of camera RAW files.
// It never decodes the sensor data: every RAW format carries a JPEG made by
// the camera, which is plenty for judging focus and composition.
//
// Strategies, in order:
//  1. TIFF-family (CR2, NEF, ARW, DNG, ORF, PEF...): walk the IFD tree and
//     take the largest JPEG referenced by it.
//  2. Fuji RAF: the header holds the JPEG offset and length.
//  3. Anything else (CR3, RW2, unknown): look for a valid JPEG in the first
//     scanWindow bytes and take the largest.
package raw

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/jpeg"
	"io"
	"os"
	"strings"
	"time"
)

// Info is what could be recovered from a RAW file.
type Info struct {
	JPEG        []byte // embedded preview, ready for image/jpeg
	Orientation int    // EXIF orientation from the RAW container, 0 if unknown
	Taken       int64  // capture time (unix seconds), 0 if unknown
	W, H        int    // preview dimensions
}

const (
	scanWindow  = 16 << 20 // how far the fallback looks for a JPEG
	maxPreview  = 64 << 20 // sanity cap on one embedded JPEG
	maxIFDs     = 64
	tagOrient   = 0x0112
	tagDateTime = 0x0132
	tagSubIFDs  = 0x014A
	tagExifIFD  = 0x8769
	tagJPEGOff  = 0x0201
	tagJPEGLen  = 0x0202
	tagDTOrig   = 0x9003
	tagComp     = 0x0103
	tagStripOff = 0x0111
	tagStripLen = 0x0117
)

type candidate struct{ off, n int64 }

// Preview extracts the largest embedded JPEG of the RAW file at path.
func Preview(path string) (*Info, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	head := make([]byte, 128)
	n, _ := f.ReadAt(head, 0)
	head = head[:n]

	info := &Info{}
	var cands []candidate
	switch {
	case bytes.HasPrefix(head, []byte("FUJIFILMCCD-RAW")) && len(head) >= 92:
		off := int64(binary.BigEndian.Uint32(head[84:88]))
		ln := int64(binary.BigEndian.Uint32(head[88:92]))
		cands = append(cands, candidate{off, ln})
	case len(head) >= 8 && ((head[0] == 'I' && head[1] == 'I') || (head[0] == 'M' && head[1] == 'M')):
		w := &walker{r: f, size: size, seen: map[int64]bool{}}
		w.order = binary.ByteOrder(binary.LittleEndian)
		if head[0] == 'M' {
			w.order = binary.BigEndian
		}
		w.walk(int64(w.order.Uint32(head[4:8])), 0, true, info)
		cands = w.cands
	}

	best, ok := pickLargest(f, size, cands, info)
	if !ok { // fallback: signature scan
		best, ok = scanFallback(f, size, info)
	}
	if !ok {
		return nil, errors.New("raw: no embedded JPEG preview found")
	}
	return best, nil
}

// pickLargest reads each candidate, keeps the one with most pixels.
func pickLargest(f *os.File, size int64, cands []candidate, info *Info) (*Info, bool) {
	var best []byte
	var bw, bh int
	for _, c := range cands {
		if c.off <= 0 || c.n < 4 || c.n > maxPreview || c.off+c.n > size {
			continue
		}
		buf := make([]byte, c.n)
		if _, err := f.ReadAt(buf, c.off); err != nil && err != io.EOF {
			continue
		}
		if !bytes.HasPrefix(buf, []byte{0xFF, 0xD8, 0xFF}) {
			continue
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(buf))
		if err != nil {
			continue
		}
		if cfg.Width*cfg.Height > bw*bh {
			best, bw, bh = buf, cfg.Width, cfg.Height
		}
	}
	if best == nil {
		return nil, false
	}
	info.JPEG, info.W, info.H = best, bw, bh
	return info, true
}

func scanFallback(f *os.File, size int64, info *Info) (*Info, bool) {
	n := size
	if n > scanWindow {
		n = scanWindow
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, 0); err != nil && err != io.EOF {
		return nil, false
	}
	var best []byte
	var bw, bh int
	sig := []byte{0xFF, 0xD8, 0xFF}
	for i := 0; ; {
		j := bytes.Index(buf[i:], sig)
		if j < 0 {
			break
		}
		at := i + j
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(buf[at:])); err == nil && cfg.Width*cfg.Height > bw*bh {
			best, bw, bh = buf[at:], cfg.Width, cfg.Height
		}
		i = at + 3
	}
	if best == nil {
		return nil, false
	}
	info.JPEG, info.W, info.H = best, bw, bh
	return info, true
}

type entry struct {
	tag, typ uint16
	count    uint32
	val      [4]byte // raw value/offset field
}

type walker struct {
	r     io.ReaderAt
	size  int64
	order binary.ByteOrder
	seen  map[int64]bool
	cands []candidate
}

func (w *walker) u32(b []byte) uint32 { return w.order.Uint32(b) }

// scalar returns the first value of a SHORT or LONG entry.
func (w *walker) scalar(e entry) int64 {
	switch e.typ {
	case 3:
		return int64(w.order.Uint16(e.val[:2]))
	case 4:
		return int64(w.u32(e.val[:]))
	}
	return 0
}

// longs returns up to 16 LONG values of an entry (SubIFDs offsets etc.).
func (w *walker) longs(e entry) []int64 {
	if e.typ != 4 || e.count == 0 {
		return nil
	}
	if e.count == 1 {
		return []int64{int64(w.u32(e.val[:]))}
	}
	n := int(e.count)
	if n > 16 {
		n = 16
	}
	buf := make([]byte, 4*n)
	if _, err := w.r.ReadAt(buf, int64(w.u32(e.val[:]))); err != nil && err != io.EOF {
		return nil
	}
	out := make([]int64, n)
	for i := range out {
		out[i] = int64(w.u32(buf[4*i:]))
	}
	return out
}

func (w *walker) ascii(e entry) string {
	if e.typ != 2 || e.count == 0 || e.count > 64 {
		return ""
	}
	if e.count <= 4 {
		return strings.TrimRight(string(e.val[:e.count]), "\x00 ")
	}
	buf := make([]byte, e.count)
	if _, err := w.r.ReadAt(buf, int64(w.u32(e.val[:]))); err != nil && err != io.EOF {
		return ""
	}
	return strings.TrimRight(string(buf), "\x00 ")
}

// walk reads one IFD and everything it points to. top is true for IFD0, the
// only one whose orientation/date describe the picture.
func (w *walker) walk(off int64, depth int, top bool, info *Info) {
	if off <= 0 || off+2 > w.size || depth > 4 || len(w.seen) > maxIFDs || w.seen[off] {
		return
	}
	w.seen[off] = true
	var nb [2]byte
	if _, err := w.r.ReadAt(nb[:], off); err != nil {
		return
	}
	n := int(w.order.Uint16(nb[:]))
	if n > 512 {
		return
	}
	buf := make([]byte, n*12+4)
	if _, err := w.r.ReadAt(buf, off+2); err != nil && err != io.EOF {
		return
	}
	var jOff, jLen, comp, sOff, sLen int64
	for i := 0; i < n; i++ {
		b := buf[i*12:]
		e := entry{tag: w.order.Uint16(b), typ: w.order.Uint16(b[2:]), count: w.u32(b[4:])}
		copy(e.val[:], b[8:12])
		switch e.tag {
		case tagOrient:
			if top && info.Orientation == 0 {
				info.Orientation = int(w.scalar(e))
			}
		case tagDateTime:
			if top && info.Taken == 0 {
				info.Taken = parseTime(w.ascii(e))
			}
		case tagDTOrig:
			if t := parseTime(w.ascii(e)); t != 0 {
				info.Taken = t
			}
		case tagJPEGOff:
			jOff = w.scalar(e)
		case tagJPEGLen:
			jLen = w.scalar(e)
		case tagComp:
			comp = w.scalar(e)
		case tagStripOff:
			sOff = w.scalar(e)
		case tagStripLen:
			sLen = w.scalar(e)
		case tagSubIFDs:
			for _, o := range w.longs(e) {
				w.walk(o, depth+1, false, info)
			}
		case tagExifIFD:
			w.walk(w.scalar(e), depth+1, false, info)
		}
	}
	if jOff > 0 && jLen > 0 {
		w.cands = append(w.cands, candidate{jOff, jLen})
	}
	if (comp == 6 || comp == 7) && sOff > 0 && sLen > 0 { // JPEG-compressed single strip
		w.cands = append(w.cands, candidate{sOff, sLen})
	}
	if next := int64(w.u32(buf[n*12:])); next != 0 {
		w.walk(next, depth, false, info)
	}
}

func parseTime(s string) int64 {
	if len(s) < 19 {
		return 0
	}
	t, err := time.ParseInLocation("2006:01:02 15:04:05", s[:19], time.Local)
	if err != nil {
		return 0
	}
	return t.Unix()
}
