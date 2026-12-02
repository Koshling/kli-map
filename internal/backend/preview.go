package backend

import (
	"cmp"
	"container/heap"
	"os"
)

// Mutable hard-link contributions stay in fixed slots until the survey ends.
// The heap ranks only entries whose measured size can no longer change.
type entryHeap struct {
	slots []int
	nodes []Territory
}

func (h entryHeap) Len() int           { return len(h.slots) }
func (h entryHeap) Less(i, j int) bool { return rank(h.nodes[h.slots[i]], h.nodes[h.slots[j]]) > 0 }
func (h entryHeap) Swap(i, j int)      { h.slots[i], h.slots[j] = h.slots[j], h.slots[i] }
func (h *entryHeap) Push(x any)        { h.slots = append(h.slots, x.(int)) }
func (h *entryHeap) Pop() any {
	i := len(h.slots) - 1
	x := h.slots[i]
	h.slots = h.slots[:i]
	return x
}
func rank(a, b Territory) int {
	if n := cmp.Compare(b.Bytes, a.Bytes); n != 0 {
		return n
	}
	return cmp.Compare(a.Name, b.Name)
}
func (h *entryHeap) keep(view *Snapshot, at, limit int) int {
	h.nodes = view.Children
	if h.Len() < limit {
		h.slots = append(h.slots, at)
		if len(h.slots) == limit {
			heap.Init(h)
		}
		return at
	}
	view.Limited = true
	slot := -1
	worst := h.slots[0]
	if rank(view.Children[at], view.Children[worst]) < 0 {
		slot = worst
		view.Children[worst] = view.Children[at]
		heap.Fix(h, 0)
	}
	view.Children[at] = Territory{}
	view.Children = view.Children[:at]
	return slot
}
func limitChildren(view *Snapshot, limit int) {
	if len(view.Children) <= limit {
		return
	}
	var ranked entryHeap
	retained := Snapshot{Children: make([]Territory, 0, limit+1)}
	for _, child := range view.Children {
		at := len(retained.Children)
		retained.Children = append(retained.Children, child)
		ranked.keep(&retained, at, limit)
	}
	view.Children = retained.Children
	view.Limited = true
}

const (
	previewDirectories = 12
	previewEntries     = 256
)

func (s *traversal) surveyPreview(dir *os.File, child int) error {
	parent := s.snapshot.Children[child]
	view := &Snapshot{Current: parent, Mode: s.snapshot.Mode, LeafComplete: true}
	s.active = view
	var stable entryHeap
	s.linkedDirectory = false
	err := s.each(dir, func(e entry) {
		s.linkedEntry = false
		s.sub = len(view.Children)
		view.Children = append(view.Children, Territory{ID: parent.ID.child(e.name), Parent: parent.ID, Name: e.name, Kind: e.kind})
		issues := s.snapshot.Issues
		kind, err := s.visit(dir, e, child, 2)
		node := &view.Children[s.sub]
		node.Kind, node.State = kind, childState(kind, err, issues != s.snapshot.Issues, s.ctx.Err() != nil)
		view.ChildCount++
		if node.State == Unavailable {
			view.UnavailableChildren++
		}
		if kind == Directory || s.linkedEntry {
			view.LeafComplete = false
		}
		if s.linkedEntry {
			s.linkedDirectory = true
		} else {
			stable.keep(view, s.sub, previewEntries)
		}
	})
	s.active, s.sub = nil, -1
	if s.linkedDirectory {
		s.pinned[child] = view
	} else {
		s.keepPreview(child, view)
	}
	return err
}

func (s *traversal) keepPreview(child int, view *Snapshot) {
	if len(s.previews) == previewDirectories {
		smallest := child
		for i := range s.previews {
			a, b := s.snapshot.Children[i], s.snapshot.Children[smallest]
			if a.Bytes < b.Bytes || a.Bytes == b.Bytes && a.Name > b.Name {
				smallest = i
			}
		}
		if smallest == child {
			return
		}
		delete(s.previews, smallest)
	}
	s.previews[child] = view
}

func (s *traversal) adjustPreview(child, sub int, bytes uint64, add bool) {
	if sub < 0 {
		return
	}
	view := s.active
	if view == nil || view.Current.ID != s.snapshot.Children[child].ID {
		view = s.previews[child]
		if view == nil {
			view = s.pinned[child]
		}
	}
	if view != nil {
		if add {
			view.Children[sub].Bytes += bytes
		} else {
			view.Children[sub].Bytes -= bytes
		}
	}
}

func (s *traversal) finishPreviews() []Snapshot {
	for child, view := range s.pinned {
		s.keepPreview(child, view)
	}
	if len(s.previews) == 0 {
		return nil
	}
	previews := make([]Snapshot, 0, len(s.previews))
	for i := range s.snapshot.Children {
		if view := s.previews[i]; view != nil {
			view.SurveyedAt = s.snapshot.SurveyedAt
			view.Current = s.snapshot.Children[i]
			limitChildren(view, previewEntries)
			orderChildren(view.Children)
			previews = append(previews, *view)
		}
	}
	return previews
}

func DemoScanAtlas(v Volume, target ID, mode SizeMode) Snapshot {
	view := DemoScan(v, target, mode)
	for _, child := range view.Children {
		if len(view.Previews) == previewDirectories {
			break
		}
		if child.Kind == Directory {
			view.Previews = append(view.Previews, DemoScan(v, child.ID, mode))
		}
	}
	return view
}
