// Package thumb makes small JPEG thumbnails, honouring EXIF orientation.
package thumb

import (
	"bytes"
	"image"
	"image/jpeg"
	"io"
	"os"

	"github.com/rwcarlsen/goexif/exif"

	"photocurator/internal/heic"
	"photocurator/internal/raw"
	"photocurator/internal/sniff"
)

// Make decodes the JPEG or HEIC at path and writes a JPEG whose longest side is <= max.
func Make(path string, max int, w io.Writer) error {
	kind, err := sniff.File(path)
	if err != nil {
		return err
	}
	if kind == sniff.HEIC {
		img, _, err := heic.Decode(path) // libheif already applied the orientation
		if err != nil {
			return err
		}
		return jpeg.Encode(w, shrink(img, max), &jpeg.Options{Quality: 80})
	}
	if kind == sniff.RAW {
		info, err := raw.Preview(path)
		if err != nil {
			return err
		}
		img, err := jpeg.Decode(bytes.NewReader(info.JPEG))
		if err != nil {
			return err
		}
		o := info.Orientation
		if o == 0 { // fall back to the preview's own EXIF
			o = 1
			if x, err := exif.Decode(bytes.NewReader(info.JPEG)); err == nil {
				if t, err := x.Get(exif.Orientation); err == nil {
					if v, err := t.Int(0); err == nil {
						o = v
					}
				}
			}
		}
		return jpeg.Encode(w, orientate(shrink(img, max), o), &jpeg.Options{Quality: 80})
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	orient := 1
	if x, err := exif.Decode(f); err == nil {
		if t, err := x.Get(exif.Orientation); err == nil {
			if v, err := t.Int(0); err == nil {
				orient = v
			}
		}
	}
	if _, err := f.Seek(0, 0); err != nil {
		return err
	}
	img, err := jpeg.Decode(f)
	if err != nil {
		return err
	}
	return jpeg.Encode(w, orientate(shrink(img, max), orient), &jpeg.Options{Quality: 80})
}

// shrink averages a 2x2 neighbourhood per output pixel (box-ish filter).
func shrink(src image.Image, max int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw, sh
	if sw >= sh && sw > max {
		dw, dh = max, sh*max/sw
	} else if sh > sw && sh > max {
		dw, dh = sw*max/sh, max
	}
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		y0, y1 := y*sh/dh, (y+1)*sh/dh
		for x := 0; x < dw; x++ {
			x0, x1 := x*sw/dw, (x+1)*sw/dw
			var r, g, bl, n uint32
			// up to 4 sample points inside the source cell
			for _, p := range [4][2]int{{x0, y0}, {x1 - 1, y0}, {x0, y1 - 1}, {x1 - 1, y1 - 1}} {
				px, py := p[0], p[1]
				if px < x0 {
					px = x0
				}
				if py < y0 {
					py = y0
				}
				cr, cg, cb, _ := src.At(b.Min.X+px, b.Min.Y+py).RGBA()
				r += cr >> 8
				g += cg >> 8
				bl += cb >> 8
				n++
			}
			o := dst.PixOffset(x, y)
			dst.Pix[o], dst.Pix[o+1], dst.Pix[o+2], dst.Pix[o+3] = uint8(r/n), uint8(g/n), uint8(bl/n), 255
		}
	}
	return dst
}

// orientate applies EXIF orientation 3 (180), 6 (90 CW) and 8 (90 CCW).
// Mirrored variants (2,4,5,7) are rare in practice and left as is.
func orientate(src *image.RGBA, o int) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	var dst *image.RGBA
	var at func(x, y int) (int, int)
	switch o {
	case 3:
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
		at = func(x, y int) (int, int) { return w - 1 - x, h - 1 - y }
	case 6:
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
		at = func(x, y int) (int, int) { return h - 1 - y, x }
	case 8:
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
		at = func(x, y int) (int, int) { return y, w - 1 - x }
	default:
		return src
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dx, dy := at(x, y)
			copy(dst.Pix[dst.PixOffset(dx, dy):dst.PixOffset(dx, dy)+4], src.Pix[src.PixOffset(x, y):src.PixOffset(x, y)+4])
		}
	}
	return dst
}
