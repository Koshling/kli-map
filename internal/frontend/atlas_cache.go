package frontend

import (
	"context"
	"maps"
	"slices"
	"time"

	"kli-map/internal/backend"
)

const cacheExitWait = 250 * time.Millisecond

type cacheUpdate struct {
	volumes []backend.Volume
	views   map[backend.ID]backend.Snapshot
}

func (a *app) startCache() func() {
	cache, err := backend.OpenSurveyCache(a.mode)
	if err != nil {
		return func() {}
	}
	a.cache = &cache
	a.surveys = make(map[backend.ID]backend.Snapshot)
	updates := make(chan cacheUpdate, 1)
	a.cacheUpdates = updates
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(done)
		for update := range updates {
			// A read-only or unavailable cache directory leaves the atlas usable.
			_ = cache.Save(ctx, update.volumes, update.views)
		}
	}()
	return func() {
		defer cancel()
		close(updates)
		timer := time.NewTimer(cacheExitWait)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
}

func (a *app) saveCache() {
	if a.cacheUpdates == nil {
		return
	}
	// Only the UI loop publishes. Replace a pending write with the newest
	// state if the previous write has not started yet.
	select {
	case <-a.cacheUpdates:
	default:
	}
	a.cacheUpdates <- cacheUpdate{slices.Clone(a.volumes), maps.Clone(a.surveys)}
}

func (a *app) saveRoot(view backend.Snapshot) {
	if a.surveys == nil {
		return
	}
	id := view.Current.ID
	_, known := a.surveys[id]
	switch {
	case view.Current.State == backend.Complete ||
		view.Current.State == backend.Partial && (!known || view.AccessDenied):
		a.surveys[id] = view
	case view.AccessDenied || view.Missing:
		delete(a.surveys, id)
	default:
		return
	}
	a.saveCache()
}

func (a *app) forgetMounts(invalid map[string]bool) {
	changed := false
	for id := range a.surveys {
		if invalid[id.Volume] {
			delete(a.surveys, id)
			changed = true
		}
	}
	if changed {
		a.saveCache()
	}
}

func (a *app) invalidateRootEstimate(v backend.Volume) {
	id := v.Root()
	if view, ok := a.atlas.snapshots[id]; ok && view.Cached {
		delete(a.atlas.snapshots, id)
		a.atlas.frame, a.atlas.pathDirty = nil, true
	}
	if a.target.Volume == id.Volume && a.view.Cached {
		a.view = scanningView(v, a.target, a.mode)
		a.view.Current.State = backend.Unexplored
	}
	if _, ok := a.surveys[id]; ok {
		delete(a.surveys, id)
		a.saveCache()
	}
}

func changedMounts(old, current []backend.Volume) map[string]bool {
	mounts := make(map[string]backend.Volume, len(current))
	for _, v := range current {
		mounts[v.ID] = v
	}
	invalid := make(map[string]bool)
	for _, v := range old {
		if mounted, ok := mounts[v.ID]; !ok || !v.SameMount(mounted) {
			invalid[v.ID] = true
		}
	}
	return invalid
}
