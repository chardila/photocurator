//go:build !noheic && cgo

// Package heic decodes HEIC/HEIF images with the system libheif (via cgo).
// Build with -tags noheic to compile without libheif; Decode then fails.
package heic

/*
#cgo pkg-config: libheif
#include <libheif/heif.h>
#include <stdlib.h>
*/
import "C"

import (
	"errors"
	"fmt"
	"image"
	"unsafe"
)

const Supported = true

// MEMORY BUDGET (goal: stay under 1 GB). Measured on 200 iPhone HEICs
// (12 MP), 8-core machine, libheif 1.21.2:
//
//	analyze, 8 workers (luma path):      ~505 MB peak, 23 s
//	serve: startup analysis:             ~515 MB peak
//	serve: + 70 thumbnails, 16 parallel: ~715 MB peak
//	serve: + 30 full views, 16 parallel: ~980 MB peak  <-- close to the limit
//
// What brought it down from 2.1 GB: libheif limited to 1 decoding thread
// (its per-decode thread pools were leaking ~4 MB each), luma-only decode for
// analysis (no RGBA buffer, no Go copy, no rotation), malloc_trim after each
// decode, and the concurrency caps below. Remaining cost is libheif's own
// working memory, roughly 100 MB per decode in flight, which Go's GC cannot
// reclaim. If the full-view peak must go lower: cut colorSlots to 1, or have
// the viewer use the HEIC's embedded thumbnail instead of a full decode.
//
// A full 12 MP decode costs tens of MB in libheif plus the Go copy, so only
// a few run at once no matter how many workers the caller has.
var slots = make(chan struct{}, 4)

// Full-colour decodes (thumbnails, viewer) hold an RGBA copy on top of
// libheif's own buffers, so they get a tighter limit than luma-only analysis.
var colorSlots = make(chan struct{}, 2)

func herr(e C.struct_heif_error) error {
	if e.code == C.heif_error_Ok {
		return nil
	}
	return fmt.Errorf("libheif: %s", C.GoString(e.message))
}

// Decode returns the primary image as 8-bit RGBA with EXIF orientation
// already applied by libheif, plus the raw TIFF-formatted EXIF block (or nil).
func Decode(path string) (*image.RGBA, []byte, error) {
	colorSlots <- struct{}{}
	defer func() { trim(); <-colorSlots }()
	ctx := C.heif_context_alloc()
	if ctx == nil {
		return nil, nil, errors.New("libheif: cannot allocate context")
	}
	defer C.heif_context_free(ctx)

	// Each decode otherwise spins up its own worker threads; we already run
	// one decode per core, so keep libheif single-threaded.
	C.heif_context_set_max_decoding_threads(ctx, 1)

	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	if err := herr(C.heif_context_read_from_file(ctx, cpath, nil)); err != nil {
		return nil, nil, err
	}
	var handle *C.struct_heif_image_handle
	if err := herr(C.heif_context_get_primary_image_handle(ctx, &handle)); err != nil {
		return nil, nil, err
	}
	defer C.heif_image_handle_release(handle)

	exif := readExif(handle)

	var img *C.struct_heif_image
	if err := herr(C.heif_decode_image(handle, &img, C.heif_colorspace_RGB, C.heif_chroma_interleaved_RGBA, nil)); err != nil {
		return nil, exif, err
	}
	defer C.heif_image_release(img)

	w := int(C.heif_image_get_width(img, C.heif_channel_interleaved))
	h := int(C.heif_image_get_height(img, C.heif_channel_interleaved))
	var stride C.size_t
	data := C.heif_image_get_plane_readonly2(img, C.heif_channel_interleaved, &stride)
	if data == nil || w <= 0 || h <= 0 {
		return nil, exif, errors.New("libheif: empty image")
	}
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		row := unsafe.Slice((*byte)(unsafe.Add(unsafe.Pointer(data), uintptr(y)*uintptr(stride))), w*4)
		copy(out.Pix[y*out.Stride:y*out.Stride+w*4], row)
	}
	return out, exif, nil
}

// Luma is a downscaled 8-bit luminance raster of a HEIC image.
type Luma struct {
	W, H int // size of Pix
	SrcW int // full-size dimensions (display orientation)
	SrcH int
	Pix  []float32
}

// DecodeLuma is the cheap path for analysis: it decodes only what focus and
// hashing need. It asks libheif for the native 4:2:0 YCbCr (no colour
// conversion, no RGBA buffer), skips the rotation (irrelevant for focus and
// for comparing frames of one burst), and box-averages the Y plane straight
// out of C memory down to at most max pixels on the long side, so the
// full-size image is never copied into Go.
func DecodeLuma(path string, max int) (*Luma, []byte, error) {
	slots <- struct{}{}
	defer func() { trim(); <-slots }()
	ctx := C.heif_context_alloc()
	if ctx == nil {
		return nil, nil, errors.New("libheif: cannot allocate context")
	}
	defer C.heif_context_free(ctx)
	C.heif_context_set_max_decoding_threads(ctx, 1)

	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	if err := herr(C.heif_context_read_from_file(ctx, cpath, nil)); err != nil {
		return nil, nil, err
	}
	var handle *C.struct_heif_image_handle
	if err := herr(C.heif_context_get_primary_image_handle(ctx, &handle)); err != nil {
		return nil, nil, err
	}
	defer C.heif_image_handle_release(handle)
	exif := readExif(handle)
	srcW, srcH := int(C.heif_image_handle_get_width(handle)), int(C.heif_image_handle_get_height(handle))

	opts := C.heif_decoding_options_alloc()
	defer C.heif_decoding_options_free(opts)
	opts.ignore_transformations = 1

	var img *C.struct_heif_image
	if err := herr(C.heif_decode_image(handle, &img, C.heif_colorspace_YCbCr, C.heif_chroma_420, opts)); err != nil {
		return nil, exif, err
	}
	defer C.heif_image_release(img)

	w := int(C.heif_image_get_width(img, C.heif_channel_Y))
	h := int(C.heif_image_get_height(img, C.heif_channel_Y))
	var stride C.size_t
	data := C.heif_image_get_plane_readonly2(img, C.heif_channel_Y, &stride)
	if data == nil || w <= 0 || h <= 0 {
		return nil, exif, errors.New("libheif: empty luma plane")
	}
	bpp := int(C.heif_image_get_bits_per_pixel_range(img, C.heif_channel_Y))
	bytesPer, shift := 1, 0
	if bpp > 8 { // 10-bit HDR: samples are 16-bit; reduce to 8-bit range
		bytesPer, shift = 2, bpp-8
	}
	st := int(stride)
	plane := unsafe.Slice((*byte)(unsafe.Pointer(data)), st*h)
	at := func(x, y int) float32 {
		if bytesPer == 1 {
			return float32(plane[y*st+x])
		}
		i := y*st + x*2
		return float32((int(plane[i]) | int(plane[i+1])<<8) >> shift)
	}

	scale := 1
	for w/scale > max || h/scale > max {
		scale++
	}
	ow, oh := w/scale, h/scale
	out := &Luma{W: ow, H: oh, SrcW: srcW, SrcH: srcH, Pix: make([]float32, ow*oh)}
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			x0, y0 := x*scale, y*scale
			out.Pix[y*ow+x] = (at(x0, y0) + at(x0+scale-1, y0) + at(x0, y0+scale-1) + at(x0+scale-1, y0+scale-1)) / 4
		}
	}
	return out, exif, nil
}

// readExif returns the EXIF payload starting at the TIFF header, or nil.
func readExif(handle *C.struct_heif_image_handle) []byte {
	typ := C.CString("Exif")
	defer C.free(unsafe.Pointer(typ))
	var id C.heif_item_id
	if C.heif_image_handle_get_list_of_metadata_block_IDs(handle, typ, &id, 1) < 1 {
		return nil
	}
	size := int(C.heif_image_handle_get_metadata_size(handle, id))
	if size <= 4 {
		return nil
	}
	buf := make([]byte, size)
	if herr(C.heif_image_handle_get_metadata(handle, id, unsafe.Pointer(&buf[0]))) != nil {
		return nil
	}
	// first 4 bytes: big-endian offset from end of this field to the TIFF header
	off := int(buf[0])<<24 | int(buf[1])<<16 | int(buf[2])<<8 | int(buf[3])
	if 4+off >= len(buf) {
		return nil
	}
	return buf[4+off:]
}
