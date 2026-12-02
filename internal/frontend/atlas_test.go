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
		a.atlas.save(backend.DemoScanAtlas(v, v.Root(), a.mode))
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
		view.Children = slices.Clone(view.Children)
		slices.Reverse(view.Children)
		a.atlas.save(view)
		if !slices.Equal(original.surface, a.atlasFrame().surface) || !slices.Equal(original.land, a.atlasFrame().land) {
			t.Fatal("enumeration changed the map")
		}
		index := slices.IndexFunc(view.Children, func(node backend.Territory) bool { return node.ID.Path == "Archives" })
		if index < 0 {
			t.Fatal("Archives missing from the fixture")
		}
		view.Children[index].Bytes += 4 * 1024 * 1024
		a.atlas.save(view)
		updated := a.atlasFrame()
		if slices.Equal(original.surface, updated.surface) {
			t.Fatal("changed contribution did not change area ownership")
		}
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
	for i, glyphs := range []string{"▀▄█", "|~=", "⠉⢕⡚⢥⡩⢖⣛⠒⢪"} {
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
	selectAtlas(t, &a, a.volumes[0].Root())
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
	selectAtlas(t, &a, backend.ID{Volume: a.target.Volume, Path: "Archives"})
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

func selectAtlas(t *testing.T, a *app, id backend.ID) {
	t.Helper()
	a.atlasProjection(119, 23)
	if !a.placeCursor(id) {
		t.Fatalf("%v is not selectable on the current map", id)
	}
}

func TestAtlasSpatialArrowsAndMouse(t *testing.T) {
	a := demoAtlas(false)
	p := a.atlasProjection(119, 23)
	u := &a.atlas.ui
	a.aim(0, 0, false)
	if a.selectedID() != (backend.ID{}) {
		t.Fatal("water should clear the selection")
	}
	a.key(terminal.Right)
	a.key(terminal.Down)
	if u.x != 1 || u.y != 1 || a.busy() || u.projection != p {
		t.Fatal("the cursor should move in both axes without a survey or projection rebuild")
	}
	archive := backend.ID{Volume: a.volumes[0].ID, Path: "Archives"}
	selectAtlas(t, &a, archive)
	x, y := u.x, u.y
	a.pointer(terminal.Event{Pointer: terminal.Move, X: 0, Y: 3})
	a.pointer(terminal.Event{Pointer: terminal.Move, X: x, Y: y + 3})
	if a.selectedID() != archive || a.busy() {
		t.Fatalf("hover landed on %v", a.selectedID())
	}
	a.pointer(terminal.Event{Pointer: terminal.Inspect, X: x, Y: y + 3})
	if u.panel != panelInfo || u.inspected != archive || a.target.Volume != "" {
		t.Fatal("right click did not inspect the pointed country")
	}
	a.key(27)
	a.pointer(terminal.Event{Pointer: terminal.Select, X: x, Y: y + 3})
	if a.target != archive {
		t.Fatal("left click did not enter the visible country")
	}
	a.key(8)
	if a.target != a.volumes[0].Root() {
		t.Fatal("direct entry should preserve the hierarchy")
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
	if after := a.atlasFrame(); before.land[0].center != after.land[0].center || after.groups[v.Root()] == (mapShape{}) {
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
	for id, shape := range f.groups {
		if id.Path != "" {
			continue // Countries are deliberately inside their continent.
		}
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
			if r.color == 0 && r.target > 0 && r.actual*10 < r.target*9 {
				t.Errorf("continent %s only reached %d of %d cells", r.id.Volume, r.actual, r.target)
			}
			t.Logf("voronoi=%t %s/%s kind=%d target=%d actual=%d parts=%d point=%t", voronoi, r.id.Volume, r.id.Path, r.kind, r.target, r.actual, parts[i], r.mark >= 0)
		}
	}
}

func TestAtlasSearchSeedAndEmptyDirectory(t *testing.T) {
	a := demoAtlas(false)
	a.key('/')
	for _, key := range "写真" {
		a.key(key)
	}
	u := &a.atlas.ui
	if len(u.results) != 1 || u.results[0].ID.Path != "Мастерская/写真" || a.busy() {
		t.Fatalf("Unicode search: %v", u.results)
	}
	a.key('\r')
	if a.target.Path != "Мастерская/写真" {
		t.Fatal("search did not enter the result")
	}
	a.start(t.Context())
	receive(t, &a)
	frame := a.atlasFrame()
	if len(a.atlas.path) != 3 {
		t.Fatal("search did not retain the hierarchy")
	}
	a.key('a')
	if a.atlasFrame() == frame || a.busy() || len(a.atlas.path) != 3 {
		t.Fatal("area should rebuild the same depth from snapshots without a survey")
	}
	var persisted uint64
	a.atlas.options.SaveSeed = func(seed uint64) error { persisted = seed; return nil }
	a.key('g')
	a.key(8)
	a.key(8)
	a.key('7')
	a.key('\r')
	if persisted != 7 || a.atlas.options.Seed != 7 || !a.atlas.pathDirty || a.busy() {
		t.Fatal("new seed was not applied or persisted")
	}
	a.key(8)
	a.key(8)
	a.key(8)
	a.key('/')
	for _, key := range "Empty" {
		a.key(key)
	}
	a.key('\r')
	if a.atlas.ui.panel != panelEmpty || a.busy() {
		t.Fatal("a confirmed empty directory should show the cat without another scan")
	}
	a.key(27)
	if a.atlas.ui.panel != panelNone || a.animationInterval() != 0 {
		t.Fatal("closing the cat should stop the animation")
	}
}

func TestAtlasRefreshReturnsFromMissingDirectory(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	id := backend.ID{Volume: v.ID, Path: "Archives"}
	a.navigateAtlas(id, backend.ID{})
	a.start(t.Context())
	receive(t, &a)
	a.key('r')
	a.start(t.Context())
	receive(t, &a)
	if a.pending == nil || a.pending.kind != scanRoot || a.pending.id != v.Root() {
		t.Fatal("refresh should re-survey the ancestor volume first")
	}
	a.start(t.Context())
	receive(t, &a)
	if a.pending == nil || a.pending.id != id {
		t.Fatal("refresh should recheck the selected directory")
	}
	a.start(t.Context())
	a.accept(result{view: &backend.Snapshot{Current: backend.Territory{ID: id, State: backend.Unavailable}, Missing: true}, final: true})
	if a.target != v.Root() || !strings.Contains(a.message, "no longer available") {
		t.Fatal("a missing directory should return to the nearest available parent")
	}
	if a.pending == nil || a.pending.kind != scanRoot || a.pending.volume.ID == v.ID {
		t.Fatal("returning to the parent lost the remaining volume refresh")
	}
	a.atlasFrame()
	if len(a.atlas.path) != 1 {
		t.Fatal("refresh retained a path to the missing directory")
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

func BenchmarkAtlasFrame(b *testing.B) {
	b.Run("cursor", func(b *testing.B) {
		a := demoAtlas(false)
		a.rows(120, 30, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			a.aim(10+i%80, 11, false)
			a.rows(120, 30, 0)
		}
	})
	b.Run("resize", func(b *testing.B) {
		a := demoAtlas(false)
		a.rows(120, 30, 0)
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			a.rows(120+40*(i%2), 30+20*(i%2), 0)
		}
	})
}

func TestDeviceChangesDuringSurvey(t *testing.T) {
	a := demoAtlas(false)
	a.target = a.volumes[0].Root()
	a.job = request{kind: scan, id: a.target}
	a.result = make(chan result)
	canceled := false
	a.cancel = func() { canceled = true }
	if a.updateDevices(a.volumes) {
		t.Fatal("unchanged volumes invalidated frame")
	}
	if !a.updateDevices(a.volumes[1:]) || !canceled || a.target.Volume != "" {
		t.Fatal("removed device remained active")
	}
	for id := range a.atlas.snapshots {
		if id.Volume == a.job.id.Volume {
			t.Fatal("removed device snapshot retained")
		}
	}
}

func TestOpenReusesOnlyCompleteLeafPreview(t *testing.T) {
	for _, tc := range []struct{ leaf, limited, wantScan bool }{{true, false, false}, {true, true, true}, {false, false, true}} {
		a := demoAtlas(false)
		v := a.volumes[0]
		id := backend.ID{Volume: v.ID, Path: "leaf"}
		view := backend.Snapshot{Current: backend.Territory{ID: id, Kind: backend.Directory, State: backend.Complete}, Children: []backend.Territory{{Name: "item", Kind: backend.File}}, LeafComplete: tc.leaf, Limited: tc.limited}
		root := a.atlas.snapshots[v.Root()]
		root.Previews = []backend.Snapshot{view}
		a.atlas.save(root)
		a.open(v, id)
		if (a.pending != nil) != tc.wantScan || a.view.Current.ID != id {
			t.Fatalf("leaf=%t limited=%t pending=%v", tc.leaf, tc.limited, a.pending)
		}
	}
}

func TestLimitedSurveyAreas(t *testing.T) {
	v := backend.Volume{ID: "disk", Space: backend.Capacity{Known: true, Total: 120, Free: 20}}
	view := backend.Snapshot{Current: backend.Territory{ID: v.Root(), Bytes: 150, State: backend.Complete}, Limited: true, Children: []backend.Territory{{ID: backend.ID{Volume: v.ID, Path: "retained"}, State: backend.Complete, Bytes: 90}}}
	for _, mode := range []backend.SizeMode{backend.Logical, backend.Allocated} {
		view.Mode = mode
		for _, root := range []bool{false, true} {
			weights := territoryWeights(view, v, root, false)
			want := 90.0
			if root {
				want = 60
			}
			if weights[0].weight != want {
				t.Errorf("%s root=%t retained=%g want %g", mode, root, weights[0].weight, want)
			}
		}
	}
	v.Space.Total = 220
	weights := territoryWeights(view, v, true, false)
	totals := map[landKind]float64{}
	for _, r := range weights {
		totals[r.kind] += r.weight
	}
	if totals[political] != 90 || totals[grouped] != 60 || totals[unattributed] != 50 || totals[freeLand] != 20 {
		t.Fatalf("unexpected root balance: %v", totals)
	}
	view.Current.State = backend.Partial
	view.UnavailableChildren = 3
	if !slices.ContainsFunc(territoryWeights(view, v, true, false), func(l land) bool { return l.kind == unknownLand && l.weight > 0 }) {
		t.Error("omitted inaccessible entries lost")
	}
}

func TestMountChangesAndLookupQueue(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	volumes := slices.Clone(a.volumes)
	volumes[0].Space.Free--
	if a.updateDevices(volumes) {
		t.Fatal("free space change queued a scan")
	}
	volumes[0].Mounts = []string{"/changed"}
	a.pending = &request{kind: detail, id: v.Root(), volume: v}
	if !a.updateDevices(volumes) || a.pending == nil || a.pending.kind != scanRoot || !a.pending.volume.SameMount(volumes[0]) {
		t.Fatal("changed mount did not replace pending metadata request")
	}
	a.target = v.Root()
	a.atlas.ui.panel = panelSearch
	a.atlas.ui.query = "lost"
	a.pending = nil
	a.job = request{kind: findChildren, id: a.target, query: "lost"}
	a.cancel = func() {}
	hit := backend.Territory{ID: backend.ID{Volume: v.ID, Path: "lost"}, Name: "lost", Kind: backend.Directory}
	a.accept(result{final: true, hits: []backend.Territory{hit}})
	if len(a.atlas.ui.results) != 1 || a.atlas.ui.results[0] != hit || a.pending == nil || a.pending.kind != scanRoot {
		t.Fatal("lookup lost its results or stopped root queue")
	}
	a.job = request{kind: detail}
	a.cancel = func() {}
	a.pending = nil
	a.accept(result{final: true})
	if a.pending == nil || a.pending.kind != scanRoot {
		t.Fatal("details stopped root queue")
	}
}

func TestRepeatedAtlasNavigation(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	id := backend.ID{Volume: v.ID, Path: "Archives"}
	for i := range 24 {
		a.setSeed(uint64(i + 1))
		a.key('s')
		a.navigateAtlas(id, backend.ID{})
		for a.pending != nil {
			a.start(t.Context())
			receive(t, &a)
		}
		a.rows(80+i*4, 24+i, 0)
		if a.target != id || len(a.atlas.path) != 2 {
			t.Fatal("lost ancestry")
		}
		a.key('k')
		a.key(27)
		a.atlasNavigateBack()
		a.atlasNavigateBack()
		a.key('r')
		a.start(t.Context())
		receive(t, &a)
		a.key(27)
		if a.busy() || len(a.atlas.rootQueue) != 0 || a.target.Volume != "" {
			t.Fatal("refresh cancellation leaked work")
		}
	}
}

func TestNavigationKeepsRootSurvey(t *testing.T) {
	for _, active := range []bool{false, true} {
		a := demoAtlas(false)
		v := a.volumes[0]
		a.atlas.rootQueue = slices.Clone(a.volumes)
		a.nextRoot()
		if active {
			a.start(t.Context())
		}
		pending, running := a.pending, a.result
		a.navigateAtlas(v.Root(), backend.ID{})
		if a.target != v.Root() || a.pending != pending || a.result != running || a.discard {
			t.Fatalf("active=%v: entering the surveyed volume replaced its job", active)
		}
		a.atlasNavigateBack()
		if a.pending != pending || a.result != running || a.discard {
			t.Fatalf("active=%v: leaving the surveyed volume replaced its job", active)
		}
		if !active {
			a.start(t.Context())
		}
		receive(t, &a)
		if a.pending == nil || a.pending.id != a.volumes[1].Root() {
			t.Fatal("root queue did not advance")
		}
		other := a.pending
		a.navigateAtlas(v.Root(), backend.ID{})
		if a.pending != other {
			t.Fatal("entering a cached continent stopped the other survey")
		}
	}
}

func TestAtlasRefreshReusesFreshLeaf(t *testing.T) {
	for _, tc := range []struct {
		name          string
		state         backend.State
		leaf, limited bool
	}{
		{"complete", backend.Complete, true, false},
		{"limited", backend.Complete, true, true},
		{"non-leaf or linked", backend.Complete, false, false},
		{"partial", backend.Partial, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := demoAtlas(false)
			v := a.volumes[0]
			leaf := backend.ID{Volume: v.ID, Path: "leaf"}
			child := backend.Territory{ID: backend.ID{Volume: v.ID, Path: "leaf/file"}, Parent: leaf, Kind: backend.File, State: backend.Complete, Bytes: 25}
			a.target = leaf
			a.view = backend.Snapshot{Current: backend.Territory{ID: leaf, State: backend.Complete, Bytes: 12}}
			a.atlas.ui.refresh = leaf
			a.atlas.rootQueue = slices.Clone(a.volumes)
			a.job = request{kind: scanRoot, id: v.Root(), volume: v}
			a.cancel = func() {}
			root := a.atlas.snapshots[v.Root()]
			root.Previews = []backend.Snapshot{{Current: backend.Territory{ID: leaf, State: tc.state, Bytes: 25}, Children: []backend.Territory{child}, LeafComplete: tc.leaf, Limited: tc.limited, Mode: a.mode}}
			a.accept(result{final: true, view: &root})
			if a.pending == nil {
				t.Fatal("expected queued work")
			}
			if tc.state == backend.Complete && tc.leaf && !tc.limited {
				if a.view.Current.Bytes != 25 || a.pending.kind != scanRoot || a.pending.id != a.volumes[1].Root() {
					t.Fatal("fresh leaf was surveyed a second time")
				}
			} else if a.pending.kind != scan || a.pending.id != leaf {
				t.Fatal("incomplete or non-leaf summary must trigger a full survey")
			}
		})
	}
}
