// Package group clusters shots taken close together that look alike (bursts
// and near-duplicates) and picks the sharpest of each cluster.
package group

import (
	"math/bits"
	"sort"

	"photocurator/internal/cache"
)

type Group struct {
	Members []cache.Metrics // sorted by capture time
	Best    int             // index into Members of the sharpest frame
}

// Bursts groups images by capture time. A frame joins the current group when
// it is within maxGap seconds of the previous frame AND its hash is within
// maxDist bits of the group's first frame. Images without a capture time are
// never grouped. Only groups with 2+ members are returned.
func Bursts(ms []cache.Metrics, maxGap int64, maxDist int) []Group {
	var timed []cache.Metrics
	for _, m := range ms {
		if m.Taken > 0 {
			timed = append(timed, m)
		}
	}
	sort.Slice(timed, func(i, j int) bool {
		if timed[i].Taken != timed[j].Taken {
			return timed[i].Taken < timed[j].Taken
		}
		return timed[i].Path < timed[j].Path
	})
	var out []Group
	var cur []cache.Metrics
	flush := func() {
		if len(cur) >= 2 {
			g := Group{Members: cur}
			for i, m := range cur {
				if m.Sharp > cur[g.Best].Sharp {
					g.Best = i
				}
				_ = m
			}
			out = append(out, g)
		}
		cur = nil
	}
	for _, m := range timed {
		if len(cur) > 0 {
			prev, first := cur[len(cur)-1], cur[0]
			if m.Taken-prev.Taken > maxGap || bits.OnesCount64(m.Hash^first.Hash) > maxDist {
				flush()
			}
		}
		cur = append(cur, m)
	}
	flush()
	return out
}
