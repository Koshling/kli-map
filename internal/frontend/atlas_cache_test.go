package frontend

import (
	"strings"
	"testing"

	"kli-map/internal/backend"
)

func TestPreliminaryCacheDoesNotDelayRunningRootOrTrustLeaf(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	other := a.volumes[1]
	root := a.atlas.snapshots[v.Root()]
	root.Cached = true
	for i := range root.Previews {
		root.Previews[i].Cached = true
	}
	a.atlas.save(root)
	a.atlas.rootQueue = []backend.Volume{other, v}
	a.job = request{kind: scanRoot, volume: other, id: other.Root()}
	a.result = make(chan result)
	a.cancel = func() { t.Fatal("usable preliminary geography should let the running root finish") }
	id := backend.ID{Volume: v.ID, Path: "Empty"}
	a.open(v, id)
	if !a.view.Cached || a.atlas.ui.refresh != id || a.pending != nil {
		t.Fatal("lost cached preview or failed to prioritize confirmation")
	}
	if a.showEmptyAtlas(); a.atlas.ui.panel == panelEmpty {
		t.Fatal("an unconfirmed empty directory opened the empty panel")
	}
	if rows := a.atlasRows(100, 24, 0); !strings.Contains(rows[1], "cached") {
		t.Fatal("cached estimates were not marked")
	}
	a.cancel = func() {}
	fresh := backend.DemoScanAtlas(other, other.Root(), a.mode)
	a.accept(result{view: &fresh, final: true})
	if a.pending == nil || a.pending.kind != scan || a.pending.id != id {
		t.Fatal("foreground verification did not precede the next background root")
	}
}

func TestDiscoveryPublishesCacheBeforeOtherVolumesFinishValidation(t *testing.T) {
	a := app{atlas: newAtlas(Options{}), surveys: make(map[backend.ID]backend.Snapshot)}
	volumes := backend.DemoVolumes()
	a.job = request{kind: discover}
	a.result = make(chan result)
	a.cancel = func() {}
	a.accept(result{volumes: volumes})
	if len(a.volumes) != len(volumes) || a.pending != nil {
		t.Fatal("discovery withheld the initial world or started a root too early")
	}
	v := volumes[0]
	preliminary := backend.DemoScanAtlas(v, v.Root(), backend.Logical)
	preliminary.Cached = true
	a.accept(result{cached: &preliminary})
	if !a.atlas.snapshots[v.Root()].Cached || !a.surveys[v.Root()].Cached ||
		a.result == nil || a.pending != nil {
		t.Fatal("first cached map was not available during discovery")
	}
	a.accept(result{volumes: volumes, final: true})
	if !a.atlas.snapshots[v.Root()].Cached || a.pending == nil || a.pending.kind != scanRoot {
		t.Fatal("discovery did not retain the preliminary map and schedule fresh surveys")
	}
}

func TestExcludedCacheContributionDoesNotBecomeFreeSpace(t *testing.T) {
	v := backend.DemoVolumes()[0]
	v.Space = backend.Capacity{Known: true, Total: 1000, Free: 400}
	view := backend.Snapshot{
		Current:             backend.Territory{ID: v.Root(), State: backend.Partial, Bytes: 350},
		Children:            []backend.Territory{{ID: backend.ID{Volume: v.ID, Path: "kept"}, State: backend.Complete, Bytes: 250}},
		ChildCount:          3,
		UnavailableChildren: 1,
		Cached:              true,
		Limited:             true,
	}
	weights := make(map[landKind]float64)
	for _, region := range territoryWeights(view, v, true, false) {
		weights[region.kind] += region.weight
	}
	if weights[freeLand] != 400 || weights[grouped] != 100 ||
		weights[unknownLand]+weights[unattributed] != 250 {
		t.Fatalf("incorrect cached map weights: %v", weights)
	}
}

func TestManualRefreshInvalidatesDifferentMount(t *testing.T) {
	a := demoAtlas(false)
	old := a.volumes[0]
	a.target = old.Root()
	a.view = a.atlas.snapshots[a.target]
	a.surveys = map[backend.ID]backend.Snapshot{old.Root(): a.view}
	a.cacheRead = true
	volumes := backend.DemoVolumes()
	volumes[0].Mounts = []string{"/other-mount"}
	a.job = request{kind: discover}
	a.cancel = func() {}
	a.accept(result{volumes: volumes, final: true})
	if _, ok := a.atlas.snapshots[old.Root()]; ok || len(a.surveys) != 0 ||
		a.view.Current.State != backend.Scanning || len(a.view.Children) != 0 ||
		a.pending == nil || !a.pending.volume.SameMount(volumes[0]) {
		t.Fatal("refresh carried over the old mount's survey")
	}
}

func TestKeepGoodDiskSurveyAcrossInterruption(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	old := a.atlas.snapshots[v.Root()]
	a.surveys = map[backend.ID]backend.Snapshot{v.Root(): old}
	for _, state := range []backend.State{backend.Canceled, backend.Partial, backend.Unavailable} {
		update := old
		update.Current.State, update.Current.Bytes = state, 0
		a.saveRoot(update)
		if got := a.surveys[v.Root()]; got.Current != old.Current {
			t.Fatalf("%s discarded the last usable snapshot", state)
		}
	}
	unavailable := old
	unavailable.Current.State, unavailable.AccessDenied = backend.Unavailable, true
	a.saveRoot(unavailable)
	if len(a.surveys) != 0 {
		t.Fatal("kept a saved snapshot after access was denied")
	}
}

func TestNestedAccessFailureInvalidatesCachedRoot(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	old := a.atlas.snapshots[v.Root()]
	old.Cached = true
	a.atlas.save(old)
	a.surveys = map[backend.ID]backend.Snapshot{v.Root(): old}
	id := old.Previews[0].Current.ID
	a.target = id
	a.view = old.Previews[0]
	a.view.Cached = true
	a.job = request{kind: scan, id: id, volume: v}
	a.cancel = func() {}
	denied := scanningView(v, id, a.mode)
	denied.AccessDenied, denied.Current.State = true, backend.Unavailable
	a.accept(result{view: &denied, final: true})
	if len(a.surveys) != 0 || a.atlas.snapshots[v.Root()].Cached ||
		a.view.Cached || a.view.Current.State != backend.Unavailable {
		t.Fatal("access failure retained stale root estimates")
	}
}

func TestCancelAfterNestedAccessFailureInvalidatesCachedRoot(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	old := a.atlas.snapshots[v.Root()]
	old.Cached = true
	a.atlas.save(old)
	a.surveys = map[backend.ID]backend.Snapshot{v.Root(): old}
	id := old.Previews[0].Current.ID
	a.job = request{kind: scan, id: id, volume: v}
	denied := scanningView(v, id, a.mode)
	denied.AccessDenied = true
	a.atlas.progress = &denied
	a.cancelAtlas()
	if len(a.surveys) != 0 || a.atlas.snapshots[v.Root()].Cached {
		t.Fatal("cancellation retained a cache after a known access failure")
	}
}

func TestLimitedAtlasIncludesRetainedDirectorySummary(t *testing.T) {
	a := demoAtlas(false)
	v := a.volumes[0]
	view := a.atlas.snapshots[v.Root()]
	preview := view.Previews[0]
	view.Children = nil
	view.Limited = true
	view.Previews = []backend.Snapshot{preview}
	a.atlas.save(view)
	for _, voronoi := range []bool{false, true} {
		a.atlas.options.Voronoi = voronoi
		frame := a.atlas.build(a.volumes, backend.ID{}, backend.Snapshot{})
		if _, ok := frame.groups[preview.Current.ID]; !ok {
			t.Fatal("retained country missing from the world map")
		}
		local := a.atlas.build(a.volumes, v.Root(), view)
		if _, ok := local.groups[preview.Children[0].ID]; !ok {
			t.Fatal("retained province missing from the world map")
		}
	}
}
