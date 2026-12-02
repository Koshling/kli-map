// Package frontend connects metadata snapshots to the atlas.
package frontend

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"time"

	"kli-map/internal/backend"
	"kli-map/internal/render"
	"kli-map/internal/terminal"
)

type jobKind uint8

const (
	discover jobKind = iota
	scan
	detail
	scanRoot
	findChildren
)

type request struct {
	kind      jobKind
	volume    backend.Volume
	id        backend.ID
	directory bool
	query     string
}

type result struct {
	volumes []backend.Volume
	cached  *backend.Snapshot
	view    *backend.Snapshot
	file    *backend.Details
	err     error
	final   bool
	hits    []backend.Territory
}

type app struct {
	discoveryGeneration uint64
	mode                backend.SizeMode
	demo                bool
	volumes             []backend.Volume
	target              backend.ID
	view                backend.Snapshot
	file                *backend.Details
	index, offset       int
	message             string
	pending             *request
	job                 request
	result              <-chan result
	cancel              context.CancelFunc
	discard             bool
	atlas               *atlasState
	cache               *backend.SurveyCache
	cacheRead           bool
	surveys             map[backend.ID]backend.Snapshot
	cacheUpdates        chan cacheUpdate
}

func List(ctx context.Context, demo bool) ([]backend.Volume, error) {
	if demo {
		return backend.DemoVolumes(), nil
	}
	return backend.Volumes(ctx)
}

func Run(ctx context.Context, terminalSession *terminal.Session, out io.Writer, mode backend.SizeMode, options Options) error {
	ctx, stopJobs := context.WithCancel(ctx)
	defer stopJobs()
	a := app{mode: mode, demo: options.Demo, pending: &request{kind: discover}}
	if !options.FileDemo {
		a.atlas = newAtlas(options)
		if !options.Demo && !options.NoCache {
			stopCache := a.startCache()
			defer stopCache()
		}
	}
	resize := time.NewTicker(250 * time.Millisecond)
	defer resize.Stop()
	var animation *time.Ticker
	var ticks <-chan time.Time
	defer func() {
		if animation != nil {
			animation.Stop()
		}
		if a.cancel != nil {
			a.cancel()
		}
	}()
	var scheduled, poll <-chan time.Time
	if options.Refresh > 0 {
		t := time.NewTicker(options.Refresh)
		defer t.Stop()
		scheduled = t.C
	}
	if !options.Demo && !options.FileDemo {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		poll = t.C
	}
	var devices <-chan result
	var discoveryAtPoll uint64
	monitorCtx, stopMonitor := context.WithCancel(ctx)
	defer stopMonitor()
	var screen render.Rows
	var w, h int
	var started time.Time
	var frameInterval time.Duration
	dirty := true
	for {
		if a.result == nil && a.pending != nil {
			a.start(ctx)
		}
		interval := a.animationInterval()
		if interval > 0 && interval != frameInterval {
			if animation != nil {
				animation.Stop()
			}
			started = time.Now()
			animation = time.NewTicker(interval)
			ticks = animation.C
		} else if interval == 0 && animation != nil {
			animation.Stop()
			animation, ticks = nil, nil
		}
		frameInterval = interval
		if dirty {
			var err error
			w, h, err = terminalSession.Size()
			if err != nil {
				return err
			}
			phase := 0
			if animation != nil {
				phase = int(time.Since(started) / frameInterval)
			}
			rows := a.rows(w, h, phase)
			if options.NoColor {
				render.WithoutColor(rows)
			}
			if err := screen.Draw(out, rows, w, h); err != nil {
				return err
			}
			dirty = false
		}
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-terminalSession.Events:
			if !ok {
				return errors.New("terminal input closed")
			}
			key := event.Key
			editing := a.atlas != nil && (a.atlas.ui.panel == panelSearch || a.atlas.ui.panel == panelSeed)
			if !event.Paste && (key == 3 || !editing && (key == 'q' || key == 'Q')) {
				return nil
			}
			transition := a.atlas != nil && a.atlas.ui.oldMap != nil
			if event.Pointer != 0 {
				dirty = a.pointer(event)
			} else if !event.Paste || editing {
				dirty = a.key(key)
			}
			if transition && a.atlas.ui.oldMap == nil {
				dirty = true
			}
		case update := <-a.result:
			a.accept(update)
			dirty = true
		case <-scheduled:
			if a.pending == nil && a.result == nil {
				a.queue(request{kind: discover})
				dirty = true
			}
		case <-poll:
			if devices == nil && (!a.busy() || a.job.kind != discover) {
				ch := make(chan result, 1)
				discoveryAtPoll = a.discoveryGeneration
				devices = ch
				go func() {
					v, err := List(monitorCtx, false)
					ch <- result{volumes: v, err: err}
				}()
			}
		case update := <-devices:
			devices = nil
			if update.err == nil && discoveryAtPoll == a.discoveryGeneration && !(a.busy() && a.job.kind == discover) {
				dirty = a.updateDevices(update.volumes)
			}
		case <-ticks:
			dirty = true
		case <-resize.C:
			width, height, err := terminalSession.Size()
			if err != nil {
				return err
			}
			dirty = width != w || height != h
		}
	}
}

func (a *app) updateDevices(volumes []backend.Volume) bool {
	m := a.atlas
	current := make(map[string]backend.Volume, len(volumes))
	for _, v := range volumes {
		current[v.ID] = v
	}
	invalid := changedMounts(a.volumes, volumes)
	changed := len(volumes) != len(a.volumes) || len(invalid) != 0
	for _, v := range volumes {
		if _, ok := a.volume(v.ID); !ok || invalid[v.ID] {
			changed = true
			m.finishRoot(v.Root())
			m.rootQueue = append(m.rootQueue, v)
		}
	}
	if !changed {
		return false
	}
	selected := a.selectedID()
	a.volumes = volumes
	a.forgetMounts(invalid)
	for id := range m.snapshots {
		if invalid[id.Volume] {
			delete(m.snapshots, id)
		}
	}
	m.recent = slices.DeleteFunc(m.recent, func(id backend.ID) bool { return invalid[id.Volume] })
	m.rootQueue = slices.DeleteFunc(m.rootQueue, func(v backend.Volume) bool { return current[v.ID].ID == "" })
	if a.pending != nil && invalid[a.pending.id.Volume] {
		a.pending = nil
	}
	if a.result != nil && invalid[a.job.id.Volume] {
		a.cancel()
		a.discard = true
		m.progress = nil
	}
	if invalid[a.target.Volume] && current[a.target.Volume].ID != "" {
		v := current[a.target.Volume]
		a.view = scanningView(v, a.target, a.mode)
		m.ui.refresh = a.target
	}
	if invalid[a.target.Volume] && current[a.target.Volume].ID == "" {
		a.target = backend.ID{}
		a.view = backend.Snapshot{}
		a.file = nil
		m.path = nil
		m.ui = atlasUI{}
		a.message = "Selected volume is no longer available"
	}
	m.ui.infoLines = nil
	if invalid[m.ui.found.ID.Volume] {
		m.ui.found = backend.Territory{}
	}
	if m.ui.inspected.Volume != "" && invalid[m.ui.inspected.Volume] {
		m.ui.panel = panelNone
		m.ui.inspected = backend.ID{}
		a.file = nil
	}
	if m.ui.panel == panelSearch {
		a.searchAtlas()
		m.ui.choice = 0
	}
	m.frame = nil
	m.pathDirty = true
	if invalid[selected.Volume] {
		selected = backend.ID{}
	}
	a.restoreSelection(selected)
	if !a.busy() {
		a.nextRoot()
	}
	return true
}

func (a *app) animationInterval() time.Duration {
	if a.atlas != nil {
		u := &a.atlas.ui
		if u.oldMap != nil {
			return 32 * time.Millisecond
		}
		if u.panel == panelEmpty && !a.atlas.options.NoAnimation {
			return 145 * time.Millisecond
		}
	}
	if a.busy() {
		return 125 * time.Millisecond
	}
	return 0
}

func (a *app) busy() bool {
	return a.pending != nil || a.result != nil && !a.discard
}

func (a *app) start(parent context.Context) {
	req := *a.pending
	if req.kind == discover {
		a.discoveryGeneration++
	}
	a.pending, a.job, a.discard = nil, req, false
	ctx, cancel := context.WithCancel(parent)
	ch := make(chan result, 1)
	a.result, a.cancel = ch, cancel
	cache := a.cache
	if a.cacheRead {
		cache = nil
	}
	go func(mode backend.SizeMode, demo, atlas bool) {
		final := result{final: true}
		switch req.kind {
		case discover:
			final.volumes, final.err = List(ctx, demo)
			if cache != nil && final.err == nil {
				publish := func(update result) bool {
					select {
					case ch <- update:
						return true
					case <-ctx.Done():
						return false
					}
				}
				if publish(result{volumes: final.volumes}) {
					cache.Load(ctx, final.volumes, func(view backend.Snapshot) bool {
						return publish(result{cached: &view})
					})
				}
			}
		case scan, scanRoot:
			var view backend.Snapshot
			if demo {
				if atlas {
					view = backend.DemoScanAtlas(req.volume, req.id, mode)
				} else {
					view = backend.DemoScan(req.volume, req.id, mode)
				}
			} else {
				survey := backend.Scan
				if atlas {
					survey = backend.ScanAtlas
				}
				view = survey(ctx, req.volume, req.id, mode, func(view backend.Snapshot) {
					select {
					case ch <- result{view: &view}:
					default:
					}
				})
			}
			final.view = &view
		case findChildren:
			final.hits, final.err = backend.FindChildren(ctx, req.volume, req.id, req.query, searchLimit)
		case detail:
			var file backend.Details
			if demo && req.directory {
				file = backend.Details{Territory: backend.DemoScan(req.volume, req.id, mode).Current}
			} else if demo {
				file, final.err = backend.DemoDetail(req.volume, req.id, mode)
			} else if req.directory {
				file, final.err = backend.DirectoryDetail(ctx, req.volume, req.id, mode)
			} else {
				file, final.err = backend.Detail(ctx, req.volume, req.id, mode)
			}
			if final.err == nil {
				final.file = &file
			}
		}
		select {
		case ch <- final:
		case <-parent.Done():
		}
	}(a.mode, a.demo, a.atlas != nil)
}

func (a *app) accept(r result) {
	stale := a.discard
	if r.final {
		a.cancel()
		a.result, a.cancel = nil, nil
	}
	if stale {
		return
	}
	if a.atlas != nil && r.final {
		a.atlas.ui.infoLines = nil
	}
	if a.atlas != nil && !r.final && r.view != nil {
		// Provisional sizes would repeatedly move boundaries and locators.
		// Keep the latest progress for status and explicit cancellation.
		a.atlas.progress = r.view
		return
	}
	if r.err != nil {
		a.message = r.err.Error()
	}
	if a.atlas != nil && a.job.id.Path != "" && r.final &&
		(errors.Is(r.err, os.ErrPermission) || errors.Is(r.err, os.ErrNotExist) ||
			r.view != nil && (r.view.AccessDenied || r.view.Missing)) {
		a.invalidateRootEstimate(a.job.volume)
	}
	switch a.job.kind {
	case discover:
		if r.err != nil {
			a.nextRoot()
			return
		}
		if r.cached != nil {
			a.atlas.save(*r.cached)
			a.surveys[r.cached.Current.ID] = *r.cached
			return
		}
		old := a.selectedID()
		invalid := changedMounts(a.volumes, r.volumes)
		a.volumes = r.volumes
		if a.atlas != nil {
			a.atlas.refresh(r.volumes, invalid)
			a.forgetMounts(invalid)
			if !r.final {
				a.cacheRead = true
				return
			}
			a.atlas.ui.found = backend.Territory{}
			if invalid[a.atlas.ui.inspected.Volume] {
				a.atlas.ui.panel = panelNone
				a.atlas.ui.inspected = backend.ID{}
				a.file = nil
			}
		}
		if v, ok := a.volume(a.target.Volume); ok {
			if a.atlas == nil {
				a.queue(request{kind: scan, volume: v, id: a.target})
			} else {
				if invalid[v.ID] || a.view.Current.ID != a.target || !viewSeen(a.view) {
					a.view = scanningView(v, a.target, a.mode)
					if view, ok := a.atlas.snapshot(a.target); ok {
						a.view = view
					}
				}
				if a.target.Path != "" {
					a.atlas.ui.refresh = a.target
				}
				a.queue(request{kind: scanRoot, volume: v, id: v.Root()})
			}
		} else if a.target.Volume != "" {
			a.target, a.index, a.offset = backend.ID{}, 0, 0
			a.view, a.file = backend.Snapshot{}, nil
			if a.atlas != nil {
				a.atlas.path = nil
				a.atlas.ui = atlasUI{}
			}
			a.message = "Selected volume is no longer available"
			a.nextRoot()
		} else {
			a.restoreSelection(old)
			a.nextRoot()
		}
	case scanRoot:
		if r.view != nil {
			a.atlas.save(*r.view)
			a.saveRoot(*r.view)
			if a.target == a.job.id {
				a.view = *r.view
			}
			if a.target.Volume == a.job.id.Volume {
				a.atlas.pathDirty = true
			}
		}
		if r.final {
			a.atlas.finishRoot(a.job.id)
			a.nextRoot()
		}
	case scan:
		if r.view != nil {
			if a.atlas != nil && r.view.Missing && a.target.Path != "" {
				a.navigateAtlas(a.target.Parent(), backend.ID{})
				a.message = "Directory no longer available. Returned to its parent."
				return
			}
			old := a.selectedID()
			a.view = *r.view
			if a.atlas != nil {
				a.atlas.save(a.view)
				a.atlas.finishRoot(a.job.id)
				if a.job.id.Path == "" && r.final {
					a.saveRoot(a.view)
				}
				a.showEmptyAtlas()
			}
			a.restoreSelection(old)
			if r.final {
				a.nextRoot()
			}
		}
	case findChildren:
		u := &a.atlas.ui
		if u.panel == panelSearch && u.query == a.job.query && a.target == a.job.id {
			u.results, u.choice = r.hits, 0
			u.searched = r.err == nil
		}
		a.nextRoot()
	case detail:
		if a.selectedID() == a.job.id || a.atlas != nil && a.atlas.ui.inspected == a.job.id {
			a.file = r.file
		}
		if r.final && a.pending == nil {
			a.nextRoot()
		}
	}
	if a.atlas != nil {
		a.atlas.progress = nil
		if a.atlas.ui.panel == panelSearch && !a.atlas.ui.searched {
			a.searchAtlas()
			a.atlas.ui.choice = min(a.atlas.ui.choice, max(0, len(a.atlas.ui.results)-1))
		}
	}
}

func (a *app) stop() {
	a.pending = nil
	if a.atlas != nil {
		a.atlas.progress = nil
	}
	if a.cancel != nil {
		a.cancel()
		a.discard = true
	}
}

func (a *app) queue(r request) {
	a.stop()
	a.pending = &r
	a.message = ""
}

// A root survey stays valid when navigation can use a cached snapshot.
func (a *app) rootSurvey() (backend.ID, bool) {
	if a.pending != nil {
		return a.pending.id, a.pending.kind == scanRoot
	}
	return a.job.id, a.result != nil && !a.discard && a.job.kind == scanRoot
}

func (a *app) stopNavigationJob() {
	if _, surveying := a.rootSurvey(); !surveying {
		a.stop()
	}
}

func reusableLeaf(view backend.Snapshot) bool {
	return !view.Cached && view.Current.State == backend.Complete && !view.Limited && (len(view.Children) == 0 || view.LeafComplete)
}

func scanningView(v backend.Volume, id backend.ID, mode backend.SizeMode) backend.Snapshot {
	name := v.Name
	if id.Path != "" {
		name = id.Path
	}
	return backend.Snapshot{Current: backend.Territory{ID: id, Name: name, Kind: backend.Directory, State: backend.Scanning}, Mode: mode}
}

func (a *app) open(v backend.Volume, id backend.ID) {
	a.target = id
	a.index, a.offset, a.file = 0, 0, nil
	a.view = scanningView(v, id, a.mode)
	if a.atlas != nil {
		a.atlas.frame = nil
		preview, hasPreview := a.atlas.snapshot(id)
		if hasPreview {
			a.view = preview
		}
		if root, surveying := a.rootSurvey(); surveying && root == id {
			a.message = ""
			return
		}
		if view, ok := a.atlas.snapshots[id]; ok && !view.Cached && !a.atlas.rootWaiting(id) &&
			(view.Current.State == backend.Complete || view.Current.State == backend.Partial || view.Current.State == backend.Unavailable) {
			a.stopNavigationJob()
			a.view, a.message = view, ""
			return
		}
		if hasPreview {
			if !a.atlas.rootWaiting(v.Root()) && reusableLeaf(preview) {
				a.stopNavigationJob()
				a.message = ""
				return
			}
			if _, surveying := a.rootSurvey(); surveying && viewSeen(preview) {
				a.atlas.ui.refresh = id
				a.message = ""
				return
			}
		}
	}
	if a.atlas != nil && id.Path == "" {
		a.queue(request{kind: scanRoot, volume: v, id: id})
		return
	}
	a.queue(request{kind: scan, volume: v, id: id})
}

func (a *app) volume(id string) (backend.Volume, bool) {
	for _, v := range a.volumes {
		if v.ID == id {
			return v, true
		}
	}
	return backend.Volume{}, false
}

func (a *app) count() int {
	if a.target.Volume == "" {
		return len(a.volumes)
	}
	return len(a.view.Children)
}

func (a *app) idAt(i int) backend.ID {
	if a.target.Volume == "" {
		return a.volumes[i].Root()
	}
	return a.view.Children[i].ID
}

func (a *app) selectedID() backend.ID {
	if a.atlas != nil {
		return a.atlas.ui.selected
	}
	if a.index >= 0 && a.index < a.count() {
		return a.idAt(a.index)
	}
	return backend.ID{}
}

func (a *app) restoreSelection(id backend.ID) {
	if a.atlas != nil {
		a.atlas.ui.selected = id
		return
	}
	if id.Volume != "" {
		for i := 0; i < a.count(); i++ {
			if a.idAt(i) == id {
				a.index = i
				return
			}
		}
	}
	a.index = min(a.index, max(0, a.count()-1))
}

func (a *app) key(key rune) bool {
	if a.atlas != nil {
		return a.atlasInput(key)
	}
	switch key {
	case terminal.Up, 'k', 'K':
		a.index = max(0, a.index-1)
		a.file, a.message = nil, ""
	case terminal.Down, 'j', 'J':
		a.index = min(a.index+1, max(0, a.count()-1))
		a.file, a.message = nil, ""
	case terminal.Right, '\r', '\n':
		id := a.selectedID()
		v, ok := a.volume(id.Volume)
		if !ok {
			return false
		}
		if a.target.Volume == "" || a.view.Children[a.index].Kind == backend.Directory {
			a.open(v, id)
		} else if a.view.Children[a.index].Kind == backend.File {
			// A new metadata request would interrupt the current aggregate.
			if a.busy() {
				a.message = "Wait for the scan or press Esc to cancel"
			} else {
				a.file = nil
				a.queue(request{kind: detail, volume: v, id: id})
			}
		}
	case 'r', 'R':
		a.file = nil
		a.queue(request{kind: discover})
	case 27:
		if a.busy() {
			if a.view.Current.State == backend.Scanning {
				markCanceled(&a.view)
			}
			a.stop()
			a.message = "Canceled"
			break
		}
		a.back()
	case terminal.Left, 8, 127:
		a.back()
	default:
		return false
	}
	return true
}

func (a *app) back() {
	if a.file != nil {
		a.file = nil
		return
	}
	if a.target.Volume == "" {
		return
	}
	old := a.target
	if old.Path == "" {
		a.stop()
		a.target, a.file, a.view = backend.ID{}, nil, backend.Snapshot{}
		a.message = ""
		a.index, a.offset = 0, 0
		a.restoreSelection(old)
		a.nextRoot()
		return
	}
	if v, ok := a.volume(old.Volume); ok {
		a.open(v, old.Parent())
		a.restoreSelection(old)
	}
}
