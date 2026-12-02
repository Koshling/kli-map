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
