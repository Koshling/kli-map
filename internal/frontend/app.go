// Package frontend connects metadata snapshots to the temporary map.
package frontend

import (
	"context"
	"errors"
	"io"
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
)

type request struct {
	kind   jobKind
	volume backend.Volume
	id     backend.ID
}

type result struct {
	volumes []backend.Volume
	view    *backend.Snapshot
	file    *backend.Details
	err     error
	final   bool
}

type app struct {
	mode          backend.SizeMode
	demo          bool
	volumes       []backend.Volume
	target        backend.ID
	view          backend.Snapshot
	file          *backend.Details
	index, offset int
	message       string
	pending       *request
	job           request
	result        <-chan result
	cancel        context.CancelFunc
	discard       bool
}

func List(ctx context.Context, demo bool) ([]backend.Volume, error) {
	if demo {
		return backend.DemoVolumes(), nil
	}
	return backend.Volumes(ctx)
}

func Run(ctx context.Context, terminalSession *terminal.Session, out io.Writer, mode backend.SizeMode, demo bool) error {
	a := app{mode: mode, demo: demo, pending: &request{kind: discover}}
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
	var screen render.Rows
	var w, h int
	var started time.Time
	dirty := true
	for {
		if a.result == nil && a.pending != nil {
			a.start(ctx)
		}
		if a.busy() && animation == nil {
			started = time.Now()
			animation = time.NewTicker(125 * time.Millisecond)
			ticks = animation.C
		} else if !a.busy() && animation != nil {
			animation.Stop()
			animation, ticks = nil, nil
		}
		if dirty {
			var err error
			w, h, err = terminalSession.Size()
			if err != nil {
				return err
			}
			phase := 0
			if animation != nil {
				phase = int(time.Since(started) / (125 * time.Millisecond))
			}
			if err := screen.Draw(out, a.rows(w, h, phase), w, h); err != nil {
				return err
			}
			dirty = false
		}
		select {
		case <-ctx.Done():
			return nil
		case key, ok := <-terminalSession.Keys:
			if !ok {
				return errors.New("terminal input closed")
			}
			if key == 'q' || key == 'Q' || key == 3 {
				return nil
			}
			dirty = a.key(key)
		case update := <-a.result:
			a.accept(update)
			dirty = true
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

func (a *app) busy() bool {
	return a.pending != nil || a.result != nil && !a.discard
}

func (a *app) start(parent context.Context) {
	req := *a.pending
	a.pending, a.job, a.discard = nil, req, false
	ctx, cancel := context.WithCancel(parent)
	ch := make(chan result, 1)
	a.result, a.cancel = ch, cancel
	go func(mode backend.SizeMode, demo bool) {
		final := result{final: true}
		switch req.kind {
		case discover:
			final.volumes, final.err = List(ctx, demo)
		case scan:
			var view backend.Snapshot
			if demo {
				view = backend.DemoScan(req.volume, req.id, mode)
			} else {
				view = backend.Scan(ctx, req.volume, req.id, mode, func(view backend.Snapshot) {
					select {
					case ch <- result{view: &view}:
					default:
					}
				})
			}
			final.view = &view
		case detail:
			var file backend.Details
			if demo {
				file, final.err = backend.DemoDetail(req.volume, req.id, mode)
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
	}(a.mode, a.demo)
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
	if r.err != nil {
		a.message = r.err.Error()
	}
	switch a.job.kind {
	case discover:
		if r.err != nil && r.volumes == nil {
			a.view.Current.State = backend.Unavailable
			return
		}
		old := a.selectedID()
		a.volumes = r.volumes
		if v, ok := a.volume(a.target.Volume); ok {
			a.queue(request{kind: scan, volume: v, id: a.target})
		} else if a.target.Volume != "" {
			a.target, a.index, a.offset = backend.ID{}, 0, 0
			a.message = "Selected volume is no longer available"
		} else {
			a.restoreSelection(old)
		}
	case scan:
		if r.view != nil {
			old := a.selectedID()
			a.view = *r.view
			a.restoreSelection(old)
		}
	case detail:
		if a.selectedID() == a.job.id {
			a.file = r.file
		}
	}
}

func (a *app) stop() {
	a.pending = nil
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

func (a *app) open(v backend.Volume, id backend.ID) {
	a.target = id
	a.index, a.offset, a.file = 0, 0, nil
	name := v.Name
	if id.Path != "" {
		name = id.Path
	}
	a.view = backend.Snapshot{Current: backend.Territory{ID: id, Name: name, Kind: backend.Directory, State: backend.Scanning}, Mode: a.mode}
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
	if a.index >= 0 && a.index < a.count() {
		return a.idAt(a.index)
	}
	return backend.ID{}
}

func (a *app) restoreSelection(id backend.ID) {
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
			a.stop()
			if a.view.Current.State == backend.Scanning {
				a.view.Current.State = backend.Canceled
				for i := range a.view.Children {
					if a.view.Children[i].State == backend.Scanning {
						a.view.Children[i].State = backend.Canceled
					}
				}
			}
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
		return
	}
	if v, ok := a.volume(old.Volume); ok {
		a.open(v, old.Parent())
	}
}
