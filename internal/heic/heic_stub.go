//go:build noheic || !cgo

package heic

import (
	"errors"
	"image"
)

const Supported = false

// Decode always fails: this binary was built without libheif.
func Decode(path string) (*image.RGBA, []byte, error) {
	return nil, nil, errors.New("built without HEIC support (tag noheic)")
}

// Luma mirrors the cgo type so callers compile without libheif.
type Luma struct {
	W, H, SrcW, SrcH int
	Pix              []float32
}

func DecodeLuma(path string, max int) (*Luma, []byte, error) {
	return nil, nil, errors.New("built without HEIC support (tag noheic)")
}
