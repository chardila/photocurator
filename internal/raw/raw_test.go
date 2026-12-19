package raw

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func jpg(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type ent struct {
	tag, typ uint16
	count    uint32
	val      uint32
}

// ifd serialises one little-endian IFD at the given absolute offset.
func ifd(es []ent, next uint32) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, uint16(len(es)))
	for _, e := range es {
		binary.Write(&b, binary.LittleEndian, e.tag)
		binary.Write(&b, binary.LittleEndian, e.typ)
		binary.Write(&b, binary.LittleEndian, e.count)
		binary.Write(&b, binary.LittleEndian, e.val)
	}
	binary.Write(&b, binary.LittleEndian, next)
	return b.Bytes()
}

func write(t *testing.T, name string, data []byte) string {
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A fake NEF/ARW-style file: IFD0 (orientation, ExifIFD, SubIFDs) -> big
// preview in a SubIFD, plus a small thumbnail in IFD1.
func TestTIFFFamily(t *testing.T) {
	small, big := jpg(t, 40, 30), jpg(t, 320, 240)
	const dt = "2021:07:04 10:20:30\x00" // 20 bytes
	// layout: header(8) | IFD0 | IFD1 | SubIFD | ExifIFD | dt | small | big
	ifd0Len := 2 + 4*12 + 4
	ifd1Len := 2 + 2*12 + 4
	subLen := 2 + 2*12 + 4
	exLen := 2 + 1*12 + 4
	o0 := uint32(8)
	o1 := o0 + uint32(ifd0Len)
	oSub := o1 + uint32(ifd1Len)
	oEx := oSub + uint32(subLen)
	oDT := oEx + uint32(exLen)
	oSmall := oDT + uint32(len(dt))
	oBig := oSmall + uint32(len(small))

	var f bytes.Buffer
	f.WriteString("II*\x00")
	binary.Write(&f, binary.LittleEndian, o0)
	f.Write(ifd([]ent{
		{0x0112, 3, 1, 6},    // orientation 6
		{0x0132, 2, 20, oDT}, // DateTime (will be overridden by DateTimeOriginal)
		{0x014A, 4, 1, oSub}, // SubIFDs
		{0x8769, 4, 1, oEx},  // ExifIFD
	}, o1))
	f.Write(ifd([]ent{{0x0201, 4, 1, oSmall}, {0x0202, 4, 1, uint32(len(small))}}, 0))
	f.Write(ifd([]ent{{0x0201, 4, 1, oBig}, {0x0202, 4, 1, uint32(len(big))}}, 0))
	f.Write(ifd([]ent{{0x9003, 2, 20, oDT}}, 0))
	f.WriteString(dt)
	f.Write(small)
	f.Write(big)

	info, err := Preview(write(t, "x.nef", f.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if info.W != 320 || info.H != 240 {
		t.Errorf("should pick the 320x240 preview, got %dx%d", info.W, info.H)
	}
	if info.Orientation != 6 {
		t.Errorf("orientation = %d, want 6", info.Orientation)
	}
	want := time.Date(2021, 7, 4, 10, 20, 30, 0, time.Local).Unix()
	if info.Taken != want {
		t.Errorf("taken = %d, want %d", info.Taken, want)
	}
}

func TestStripCompressionJPEG(t *testing.T) { // DNG-style: preview as a JPEG strip
	pv := jpg(t, 128, 96)
	ifdLen := 2 + 3*12 + 4
	oStrip := uint32(8 + ifdLen)
	var f bytes.Buffer
	f.WriteString("MM") // big-endian file
	be := binary.BigEndian
	binary.Write(&f, be, uint16(42))
	binary.Write(&f, be, uint32(8))
	// big-endian IFD
	binary.Write(&f, be, uint16(3))
	for _, e := range []ent{{0x0103, 3, 1, 7 << 16}, {0x0111, 4, 1, oStrip}, {0x0117, 4, 1, uint32(len(pv))}} {
		binary.Write(&f, be, e.tag)
		binary.Write(&f, be, e.typ)
		binary.Write(&f, be, e.count)
		binary.Write(&f, be, e.val)
	}
	binary.Write(&f, be, uint32(0))
	f.Write(pv)
	info, err := Preview(write(t, "x.dng", f.Bytes()))
	if err != nil || info.W != 128 {
		t.Fatalf("got %+v err %v", info, err)
	}
}

func TestRAF(t *testing.T) {
	pv := jpg(t, 200, 100)
	hdr := make([]byte, 160)
	copy(hdr, "FUJIFILMCCD-RAW 0201")
	binary.BigEndian.PutUint32(hdr[84:], uint32(len(hdr)))
	binary.BigEndian.PutUint32(hdr[88:], uint32(len(pv)))
	info, err := Preview(write(t, "x.raf", append(hdr, pv...)))
	if err != nil || info.W != 200 || info.H != 100 {
		t.Fatalf("got %+v err %v", info, err)
	}
}

func TestFallbackScanAndNoPreview(t *testing.T) {
	small, big := jpg(t, 30, 30), jpg(t, 160, 120)
	var f bytes.Buffer
	f.Write(bytes.Repeat([]byte{0x00, 0xFF, 0x01}, 100)) // junk, includes stray FF bytes
	f.Write(small)
	f.Write([]byte("filler"))
	f.Write(big)
	info, err := Preview(write(t, "x.cr3", f.Bytes()))
	if err != nil || info.W != 160 {
		t.Fatalf("fallback should find the largest JPEG: %+v %v", info, err)
	}
	if _, err := Preview(write(t, "nothing.nef", bytes.Repeat([]byte("abc"), 500))); err == nil {
		t.Fatal("a file with no JPEG must return an error")
	}
}

func TestMalformedDoesNotPanicOrLoop(t *testing.T) {
	// IFD whose next pointer points back at itself, and a truncated file.
	var f bytes.Buffer
	f.WriteString("II*\x00")
	binary.Write(&f, binary.LittleEndian, uint32(8))
	f.Write(ifd(nil, 8))
	if _, err := Preview(write(t, "loop.nef", f.Bytes())); err == nil {
		t.Fatal("expected error")
	}
	if _, err := Preview(write(t, "trunc.nef", []byte("II*\x00\x08"))); err == nil {
		t.Fatal("expected error")
	}
}
