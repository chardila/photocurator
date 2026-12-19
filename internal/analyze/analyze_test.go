package analyze

import (
	"math/rand"
	"testing"
)

func noise(w, h int, seed int64) *Gray {
	r := rand.New(rand.NewSource(seed))
	g := &Gray{W: w, H: h, Pix: make([]float32, w*h)}
	for i := range g.Pix {
		g.Pix[i] = float32(r.Intn(256))
	}
	return g
}

func blur(g *Gray, passes int) *Gray {
	cur := g
	for p := 0; p < passes; p++ {
		n := &Gray{W: g.W, H: g.H, Pix: make([]float32, len(g.Pix))}
		for y := 1; y < g.H-1; y++ {
			for x := 1; x < g.W-1; x++ {
				i := y*g.W + x
				n.Pix[i] = (cur.Pix[i] + cur.Pix[i-1] + cur.Pix[i+1] + cur.Pix[i-g.W] + cur.Pix[i+g.W]) / 5
			}
		}
		cur = n
	}
	return cur
}

func TestBlurLowersSharpness(t *testing.T) {
	s := noise(256, 256, 1)
	if Sharpness(blur(s, 4)) >= Sharpness(s)/10 {
		t.Fatal("blurred image should score far lower than the sharp one")
	}
}

func TestHashStableUnderBlurDistinctAcrossScenes(t *testing.T) {
	// smooth gradient scene + mild blur should keep the hash; a different scene should not
	a := &Gray{W: 256, H: 256, Pix: make([]float32, 256*256)}
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			a.Pix[y*256+x] = float32((x*x + y*3) % 251)
		}
	}
	b := noise(256, 256, 7)
	pop := func(x uint64) int {
		n := 0
		for ; x != 0; x &= x - 1 {
			n++
		}
		return n
	}
	if d := pop(DHash(a) ^ DHash(blur(a, 1))); d > 12 {
		t.Fatalf("hash moved %d bits under mild blur", d)
	}
	if d := pop(DHash(a) ^ DHash(b)); d < 12 {
		t.Fatalf("different scenes only %d bits apart", d)
	}
}
