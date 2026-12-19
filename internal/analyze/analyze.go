// Package analyze measures a JPEG: capture time, focus, and a perceptual hash.
package analyze

import (
	"bytes"
	"image"
	"image/jpeg"
	"math"
	"os"
	"sort"

	"github.com/rwcarlsen/goexif/exif"

	"photocurator/internal/cache"
	"photocurator/internal/heic"
	"photocurator/internal/raw"
	"photocurator/internal/sniff"
)

const workSize = 1024 // longest side after downscale; makes scores comparable across resolutions

// File decodes path (JPEG or HEIC, detected by content) and returns its metrics.
func File(path string) (cache.Metrics, error) {
	m := cache.Metrics{Path: path}
	kind, err := sniff.File(path)
	if err != nil {
		return m, err
	}
	var img image.Image
	switch kind {
	case sniff.HEIC:
		l, exifBytes, err := heic.DecodeLuma(path, workSize)
		if err != nil {
			return m, err
		}
		if x, err := exif.Decode(bytes.NewReader(exifBytes)); err == nil {
			if t, err := x.DateTime(); err == nil {
				m.Taken = t.Unix()
			}
		}
		m.W, m.H = l.SrcW, l.SrcH
		g := &Gray{W: l.W, H: l.H, Pix: l.Pix}
		m.Sharp = Sharpness(g)
		m.Hash = DHash(g)
		return m, nil
	case sniff.RAW:
		info, err := raw.Preview(path)
		if err != nil {
			return m, err
		}
		m.Taken = info.Taken
		if m.Taken == 0 { // some containers (CR3, RAF) keep the date in the preview's EXIF
			if x, err := exif.Decode(bytes.NewReader(info.JPEG)); err == nil {
				if t, err := x.DateTime(); err == nil {
					m.Taken = t.Unix()
				}
			}
		}
		if img, err = jpeg.Decode(bytes.NewReader(info.JPEG)); err != nil {
			return m, err
		}
	default: // JPEG
		f, err := os.Open(path)
		if err != nil {
			return m, err
		}
		defer f.Close()
		if x, err := exif.Decode(f); err == nil {
			if t, err := x.DateTime(); err == nil {
				m.Taken = t.Unix()
			}
		}
		if _, err := f.Seek(0, 0); err != nil {
			return m, err
		}
		if img, err = jpeg.Decode(f); err != nil {
			return m, err
		}
	}
	b := img.Bounds()
	m.W, m.H = b.Dx(), b.Dy()
	g := gray(img, workSize)
	m.Sharp = Sharpness(g)
	m.Hash = DHash(g)
	return m, nil
}

// Gray is an 8-bit grayscale raster.
type Gray struct {
	W, H int
	Pix  []float32
}

// gray downsamples img by box averaging so its longest side is <= max.
func gray(img image.Image, max int) *Gray {
	// Fast path: JPEGs decode to YCbCr, whose Y plane is already luma.
	if yc, ok := img.(*image.YCbCr); ok {
		return grayFromY(yc, max)
	}
	if rg, ok := img.(*image.RGBA); ok {
		return grayFromRGBA(rg, max)
	}
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	scale := 1
	for sw/scale > max || sh/scale > max {
		scale++
	}
	w, h := sw/scale, sh/scale
	g := &Gray{W: w, H: h, Pix: make([]float32, w*h)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum float32
			// sample up to 4 points per cell: cheap and good enough for focus/hash
			for _, o := range [4][2]int{{0, 0}, {scale - 1, 0}, {0, scale - 1}, {scale - 1, scale - 1}} {
				r, gg, bb, _ := img.At(b.Min.X+x*scale+o[0], b.Min.Y+y*scale+o[1]).RGBA()
				sum += 0.299*float32(r>>8) + 0.587*float32(gg>>8) + 0.114*float32(bb>>8)
			}
			g.Pix[y*w+x] = sum / 4
		}
	}
	return g
}

func grayFromY(yc *image.YCbCr, max int) *Gray {
	b := yc.Bounds()
	sw, sh := b.Dx(), b.Dy()
	scale := 1
	for sw/scale > max || sh/scale > max {
		scale++
	}
	w, h := sw/scale, sh/scale
	g := &Gray{W: w, H: h, Pix: make([]float32, w*h)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum int
			for _, o := range [4][2]int{{0, 0}, {scale - 1, 0}, {0, scale - 1}, {scale - 1, scale - 1}} {
				sum += int(yc.Y[yc.YOffset(b.Min.X+x*scale+o[0], b.Min.Y+y*scale+o[1])])
			}
			g.Pix[y*w+x] = float32(sum) / 4
		}
	}
	return g
}

func grayFromRGBA(im *image.RGBA, max int) *Gray {
	b := im.Bounds()
	sw, sh := b.Dx(), b.Dy()
	scale := 1
	for sw/scale > max || sh/scale > max {
		scale++
	}
	w, h := sw/scale, sh/scale
	g := &Gray{W: w, H: h, Pix: make([]float32, w*h)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sum float32
			for _, o := range [4][2]int{{0, 0}, {scale - 1, 0}, {0, scale - 1}, {scale - 1, scale - 1}} {
				i := im.PixOffset(b.Min.X+x*scale+o[0], b.Min.Y+y*scale+o[1])
				sum += 0.299*float32(im.Pix[i]) + 0.587*float32(im.Pix[i+1]) + 0.114*float32(im.Pix[i+2])
			}
			g.Pix[y*w+x] = sum / 4
		}
	}
	return g
}

// Sharpness is the mean of the sharpest quarter of a 4x4 grid of regions,
// each scored by the variance of the Laplacian. Taking the best quarter
// instead of the mean keeps a sharp subject on a blurry background (portrait
// bokeh) from being flagged as out of focus.
func Sharpness(g *Gray) float64 {
	const n = 4
	if g.W < n*3 || g.H < n*3 {
		return 0
	}
	var scores []float64
	for ry := 0; ry < n; ry++ {
		for rx := 0; rx < n; rx++ {
			x0, x1 := rx*g.W/n+1, (rx+1)*g.W/n-1
			y0, y1 := ry*g.H/n+1, (ry+1)*g.H/n-1
			var sum, sum2, cnt float64
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					i := y*g.W + x
					l := float64(g.Pix[i-1] + g.Pix[i+1] + g.Pix[i-g.W] + g.Pix[i+g.W] - 4*g.Pix[i])
					sum += l
					sum2 += l * l
					cnt++
				}
			}
			mean := sum / cnt
			scores = append(scores, sum2/cnt-mean*mean)
		}
	}
	sort.Float64s(scores)
	top := scores[len(scores)*3/4:]
	var t float64
	for _, s := range top {
		t += s
	}
	return t / float64(len(top))
}

// DHash is a 64-bit difference hash: compares neighbouring pixels of an 9x8 thumbnail.
func DHash(g *Gray) uint64 {
	const tw, th = 9, 8
	var small [th][tw]float64
	for ty := 0; ty < th; ty++ {
		for tx := 0; tx < tw; tx++ {
			x0, x1 := tx*g.W/tw, (tx+1)*g.W/tw
			y0, y1 := ty*g.H/th, (ty+1)*g.H/th
			var s float64
			var c int
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					s += float64(g.Pix[y*g.W+x])
					c++
				}
			}
			if c > 0 {
				small[ty][tx] = s / float64(c)
			}
		}
	}
	var h uint64
	for y := 0; y < th; y++ {
		for x := 0; x < tw-1; x++ {
			h <<= 1
			if small[y][x] < small[y][x+1] {
				h |= 1
			}
		}
	}
	return h
}

var _ = math.Abs // keep math imported for future metrics
