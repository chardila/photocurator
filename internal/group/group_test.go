package group

import (
	"testing"

	"photocurator/internal/cache"
)

func TestBursts(t *testing.T) {
	ms := []cache.Metrics{
		{Path: "a", Taken: 100, Hash: 0x0, Sharp: 10},
		{Path: "b", Taken: 101, Hash: 0x1, Sharp: 50}, // same burst, sharpest
		{Path: "c", Taken: 102, Hash: 0x3, Sharp: 20},
		{Path: "d", Taken: 103, Hash: ^uint64(0), Sharp: 99}, // close in time, different scene
		{Path: "e", Taken: 500, Hash: 0x0, Sharp: 5},         // far in time
		{Path: "f", Taken: 0, Hash: 0x0, Sharp: 5},           // no EXIF time: never grouped
	}
	gs := Bursts(ms, 3, 10)
	if len(gs) != 1 || len(gs[0].Members) != 3 {
		t.Fatalf("want one group of 3, got %+v", gs)
	}
	if gs[0].Members[gs[0].Best].Path != "b" {
		t.Fatalf("best should be b, got %s", gs[0].Members[gs[0].Best].Path)
	}
}
