package sniff

import "testing"

func TestDetect(t *testing.T) {
	cases := map[string]struct {
		in   []byte
		want Kind
	}{
		"jpeg":    {[]byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0, 0, 0, 0, 0, 0, 0}, JPEG},
		"png":     {[]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0d"), PNG},
		"heic":    {[]byte("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00"), HEIC},
		"mov":     {[]byte("\x00\x00\x00\x14ftypqt  \x00\x00\x00\x00"), Video},
		"tiffLE":  {[]byte("II*\x00\x08\x00\x00\x00"), TIFF},
		"webp":    {[]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), WebP},
		"short":   {[]byte{1, 2}, Unknown},
		"garbage": {[]byte("hello world, not an image"), Unknown},
	}
	for name, c := range cases {
		if got := Detect(c.in); got != c.want {
			t.Errorf("%s: got %s want %s", name, got, c.want)
		}
	}
}
