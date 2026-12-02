package frontend

import "testing"

func TestSeededPoliticalBorders(t *testing.T) {
	for _, seed := range []uint64{7, 42, 99, 701, 2026} {
		var coast mapShape
		for _, voronoi := range []bool{false, true} {
			a := demoAtlas(voronoi)
			a.atlas.options.Seed = seed
			f := a.atlasFrame()
			edges := 0
			for p, owner := range f.surface {
				if voronoi && (owner != 0) != (coast[p/64]&(1<<(p%64)) != 0) {
					t.Fatal("political partition moved the coastline")
				}
				if owner == 0 {
					continue
				}
				if !voronoi {
					coast.add(p)
				}
				ns := neighbors(p)
				for _, n := range [2]int{ns[1], ns[3]} {
					if n >= 0 && f.surface[n] != 0 && f.surface[n] != owner {
						edges++
					}
				}
			}
			if edges == 0 {
				t.Fatal("partition has no land borders")
			}
			t.Logf("seed=%d voronoi=%t edges=%d", seed, voronoi, edges)
		}
	}
}
