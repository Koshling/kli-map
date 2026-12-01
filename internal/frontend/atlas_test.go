package frontend

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"kli-map/internal/backend"
	"kli-map/internal/render"
	"kli-map/internal/terminal"
)

func demoAtlas(voronoi bool) app {
	a := app{mode: backend.Logical, demo: true, volumes: backend.DemoVolumes(), atlas: newAtlas(Options{Seed: 42, Style: render.HalfBlock, Voronoi: voronoi})}
	for _, v := range a.volumes {
		a.atlas.save(backend.DemoScan(v, v.Root(), a.mode))
	}
	return a
}

func TestAtlasDeterminismAndStability(t *testing.T) {
	for _, voronoi := range []bool{false, true} {
		a := demoAtlas(voronoi)
		original := a.atlasFrame()
		slices.Reverse(a.volumes)
		v := a.volumes[1]
		view := a.atlas.snapshots[v.Root()]
		slices.Reverse(view.Children)
		a.atlas.save(view)
		if !slices.Equal(original.surface, a.atlasFrame().surface) || !slices.Equal(original.land, a.atlasFrame().land) {
			t.Fatal("enumeration changed the map")
		}
		for i := range view.Children {
			if view.Children[i].ID.Path == "Archives" {
				view.Children[i].Bytes += 4 * 1024 * 1024
			}
		}
		a.atlas.save(view)
		updated := a.atlasFrame()
		moved := 0
		for i := range original.land {
			if original.land[i].center != updated.land[i].center {
				moved++
			}
		}
		if moved != 0 {
			t.Fatalf("a small change moved %d centers", moved)
		}
		a.atlas.options.Seed++
		a.atlas.frame = nil
		if slices.Equal(updated.surface, a.atlasFrame().surface) {
			t.Fatal("changing the seed had no effect")
		}
	}
}

func TestAtlasSizesStylesAndNavigation(t *testing.T) {
	ansi := regexp.MustCompile("\x1b\\[[0-9;]*m")
	a := demoAtlas(false)
	a.volumes[0].Name = "East\x1b]40\a日本"
	f := a.atlasFrame()
	for i, glyphs := range []string{"▀▄█", "abcd", "⣿"} {
		for _, size := range [][2]int{{80, 24}, {120, 30}, {160, 50}, {240, 66}} {
			rows := a.rows(size[0], size[1], 0)
			if len(rows) != size[1] || !strings.Contains(rows[0], "SYNTHETIC DEMO") || !strings.Contains(rows[len(rows)-1], "Q quit") {
				t.Fatalf("incomplete frame at %v", size)
			}
			if !strings.ContainsAny(strings.Join(rows[3:len(rows)-4], ""), glyphs) {
				t.Fatalf("style %d map missing at %v", i, size)
			}
			for _, row := range rows {
				plain := ansi.ReplaceAllString(row, "")
				if strings.ContainsAny(plain, "\x1b\a\r\n") || render.Fit(plain, size[0]-1) != plain {
					t.Fatalf("unsafe or wrapping row at %v: %q", size, plain)
				}
			}
			if a.atlasFrame() != f {
				t.Fatal("resize or style change rebuilt the geometry")
			}
		}
		a.key('s')
	}
	a.key(13)
	if a.target.Path != "" || a.target.Volume == "" || a.busy() {
		t.Fatal("opening the mainland should reuse the surveyed root")
	}
	z := a.atlasFrame()
	mask := a.atlas.path[0]
	for p, r := range z.surface {
		if r != 0 && mask[p/64]&(1<<(p%64)) == 0 {
			t.Fatal("partition escaped the parent shape")
		}
	}
	a.key(13)
	if a.target.Path != "Archives" {
		t.Fatal("recursive navigation failed")
	}
	a.key(8)
	a.key(8)
	if a.target != (backend.ID{}) {
		t.Fatal("did not return to World")
	}
	a.key('a')
	for _, r := range a.atlasFrame().land {
		if r.kind == freeLand && r.actual > 0 {
			t.Fatal("confirmed free space was painted in occupied mode")
		}
	}
}

func TestAtlasSurveyRefreshAndCancel(t *testing.T) {
	a := app{mode: backend.Logical, demo: true, atlas: newAtlas(Options{Seed: 42}), pending: &request{kind: discover}}
	a.start(t.Context())
	receive(t, &a)
	a.start(t.Context())
	receive(t, &a)
	if len(a.atlas.snapshots) != 1 || a.pending == nil {
		t.Fatal("world survey did not queue the second root")
	}
	a.key(27)
	if a.busy() || len(a.atlas.rootQueue) != 0 {
		t.Fatal("cancel left a root queued")
	}
	a.key('r')
	for a.pending != nil {
		a.start(t.Context())
		receive(t, &a)
	}
	if len(a.atlas.snapshots) != len(a.volumes) {
		t.Fatal("refresh omitted a volume")
	}
}

func TestAtlasHorizontalArrowsSelect(t *testing.T) {
	a := demoAtlas(false)
	a.key(terminal.Right)
	if a.target.Volume != "" || a.selectedID() != a.volumes[1].Root() {
		t.Fatal("Right should select the next volume without entering it")
	}
	a.key(terminal.Left)
	if a.selectedID() != a.volumes[0].Root() {
		t.Fatal("Left should select the previous volume")
	}
	a.key('\r')
	a.key(terminal.Right)
	a.key(terminal.Left)
	if a.target != a.volumes[0].Root() || a.selectedID().Path != "Archives" {
		t.Fatal("arrows should change selection within the same territory")
	}
	a.key(8)
	if a.target.Volume != "" {
		t.Fatal("Backspace did not return to the world")
	}
}

func TestAtlasKeepsSurveyFrameUntilResult(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	original := a.atlasFrame()
	a.key('r')
	a.start(t.Context())
	receive(t, &a)
	refreshed := a.atlasFrame()
	if !slices.Equal(original.surface, refreshed.surface) || !slices.Equal(original.land, refreshed.land) {
		t.Fatal("starting a refresh changed the last surveyed geometry")
	}
	a.start(t.Context())
	progress := backend.Snapshot{Current: backend.Territory{ID: v.Root(), State: backend.Scanning},
		Children: []backend.Territory{{ID: backend.ID{Volume: v.ID, Path: "Still scanning"}, State: backend.Scanning}}, Visited: 512}
	a.accept(result{view: &progress})
	if a.atlasFrame() != refreshed || a.atlas.progress == nil {
		t.Fatal("progress should update status without rebuilding the frame")
	}
	a.key(27)
	receive(t, &a)
	view := a.atlas.snapshots[v.Root()]
	if view.Current.State != backend.Canceled || len(view.Children) != 1 || view.Children[0].State != backend.Canceled || a.atlas.progress != nil {
		t.Fatalf("cancel did not retain the partial survey: %+v", view)
	}
}

func TestAtlasLocatorStaysAtIDAnchor(t *testing.T) {
	b := atlasBuilder{atlasFrame: &atlasFrame{marks: make(map[int]uint8)}, atlasState: newAtlas(Options{Seed: 42})}
	cells := baseShape().cells()
	r := land{id: backend.ID{Volume: "disk", Path: "tiny"}, kind: unknownLand, center: -1}
	p := b.addMark(cells, r, 8)
	if p < 0 {
		t.Fatal("no locator assigned")
	}
	r.kind, r.center = political, cells[len(cells)-1]
	if p == cells[0] || b.addMark(cells[1:], r, 2) != p || b.marks[p] != 2 {
		t.Fatal("a new state, center, or unrelated cell moved the locator")
	}
}

func TestAtlasUsesRealScan(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "City.dat"), []byte("test fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	volumes, err := List(t.Context(), false)
	if err != nil && len(volumes) == 0 {
		t.Skipf("volume discovery unavailable: %v", err)
	}
	for _, v := range volumes {
		if len(v.Mounts) == 0 {
			continue
		}
		path, err := filepath.Rel(v.Mounts[0], dir)
		if err != nil || !filepath.IsLocal(path) || path == "." {
			continue
		}
		id := backend.ID{Volume: v.ID, Path: filepath.ToSlash(path)}
		a := app{mode: backend.Logical, volumes: volumes, atlas: newAtlas(Options{Seed: 42})}
		a.atlas.path = []mapShape{baseShape()}
		a.open(v, id)
		a.start(t.Context())
		for a.busy() {
			receive(t, &a)
		}
		if a.view.Current.State != backend.Complete || a.view.Synthetic || len(a.view.Children) != 1 || a.view.Children[0].Name != "City.dat" {
			t.Fatalf("expected scan of test directory: %+v", a.view)
		}
		for _, r := range a.atlasFrame().land {
			if r.id == a.view.Children[0].ID && r.actual > 0 {
				return
			}
		}
		t.Fatal("measured file did not reach geography")
	}
	t.Skip("test directory is outside the discovered volume roots")
}

func TestAtlasVolumeAndDirectoryChanges(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	before := a.atlasFrame()
	a.volumes = a.volumes[:1]
	a.atlas.frame = nil
	if after := a.atlasFrame(); len(after.groups) != 1 || before.land[0].center != after.land[0].center {
		t.Fatal("removing an island moved the mainland center")
	}
	view := a.atlas.snapshots[v.Root()]
	view.Children = append(view.Children[1:], backend.Territory{ID: backend.ID{Volume: v.ID, Path: "New"}, Bytes: 1 << 26, State: backend.Complete})
	a.atlas.save(view)
	f := a.atlasFrame()
	for _, r := range f.land {
		if r.id.Path == "Archives" {
			t.Fatal("deleted directory is present")
		}
		if r.id.Path == "New" && r.actual > 0 {
			return
		}
	}
	t.Fatal("added directory has no cells")
}

func TestAtlasCapacityAndStates(t *testing.T) {
	for _, free := range []uint64{0, 99, 100} {
		v := backend.Volume{ID: "test", Space: backend.Capacity{Known: true, Total: 100, Free: free}}
		id := v.Root()
		view := backend.Snapshot{Current: backend.Territory{ID: id, State: backend.Canceled}, Children: []backend.Territory{
			{ID: backend.ID{Volume: id.Volume, Path: "sparse"}, Bytes: ^uint64(0), State: backend.Complete},
			{ID: backend.ID{Volume: id.Volume, Path: "private"}, State: backend.Unavailable},
			{ID: backend.ID{Volume: id.Volume, Path: "empty"}, State: backend.Complete},
			{ID: backend.ID{Volume: id.Volume, Path: "link"}, State: backend.Excluded},
		}}
		for _, r := range territoryWeights(view, v, true, false) {
			if r.kind == freeLand && r.weight != float64(free) || r.id.Path == "empty" && r.kind != political || r.id.Path == "private" && r.kind != unknownLand {
				t.Fatalf("wrong area or state: %+v", r)
			}
		}
		const budget = 100
		var sum int
		for _, s := range sitesFor(territoryWeights(view, v, true, false), budget, 42) {
			sum += s.quota
		}
		if sum != budget {
			t.Fatalf("discrete budgets total %d, want %d", sum, budget)
		}
	}
}

func TestAtlasManyDisparateVolumes(t *testing.T) {
	a := demoAtlas(false)
	for i := range 12 {
		v := backend.Volume{ID: fmt.Sprintf("disk-%d", i), Space: backend.Capacity{Known: true, Total: uint64(1) << (3 * i)}}
		a.volumes = append(a.volumes, v)
	}
	a.volumes = append(a.volumes, backend.Volume{ID: "unknown"})
	f := a.atlasFrame()
	var occupied mapShape
	for _, shape := range f.groups {
		for i, word := range shape {
			if occupied[i]&word != 0 {
				t.Fatal("continents overlap")
			}
			occupied[i] |= word
		}
	}
	for _, disk := range a.volumes {
		found := false
		for _, r := range f.land {
			if r.id == disk.Root() && (r.center >= 0 || r.mark >= 0) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("disk %s is missing from the map", disk.ID)
		}
	}
}

func TestAtlasDemoAreas(t *testing.T) {
	for _, voronoi := range []bool{false, true} {
		a := demoAtlas(voronoi)
		f := a.atlasFrame()
		parts := make([]int, len(f.land))
		seen := make([]bool, mapCells)
		var stack []int
		for i, owner := range f.surface {
			if owner == 0 || seen[i] {
				continue
			}
			parts[owner-1]++
			seen[i] = true
			stack = append(stack, i)
			for len(stack) != 0 {
				p := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				for _, n := range neighbors(p) {
					if n >= 0 && !seen[n] && f.surface[n] == owner {
						seen[n] = true
						stack = append(stack, n)
					}
				}
			}
		}
		for i, r := range f.land {
			t.Logf("voronoi=%t %s/%s kind=%d target=%d actual=%d parts=%d point=%t", voronoi, r.id.Volume, r.id.Path, r.kind, r.target, r.actual, parts[i], r.mark >= 0)
		}
	}
}

func BenchmarkAtlas(b *testing.B) {
	for _, voronoi := range []bool{false, true} {
		for _, count := range []int{0, 4000} {
			b.Run(fmt.Sprintf("voronoi=%t/files=%d", voronoi, count), func(b *testing.B) {
				a := demoAtlas(voronoi)
				v := a.volumes[0]
				snapshot := a.atlas.snapshots[v.Root()]
				for i := range count {
					snapshot.Children = append(snapshot.Children, backend.Territory{
						ID: backend.ID{Volume: v.ID, Path: fmt.Sprintf("File-%05d", i)}, Kind: backend.File, State: backend.Complete, Bytes: uint64(i+1) * 1024,
					})
				}
				a.atlas.save(snapshot)
				b.ResetTimer()
				for range b.N {
					a.atlas.build(a.volumes, a.target, a.view)
				}
			})
		}
	}
}
