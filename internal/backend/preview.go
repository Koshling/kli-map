package backend

import (
	"cmp"
	"container/heap"
	"os"
	"slices"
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
		view.Children = append(view.Children, Territory{Name: e.name, Kind: e.kind})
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
	s.sub = -1
	return err
}

// Directory summaries compete only with other directories. Stable summaries
// own their metadata even after the corresponding root heap slot is reused.
func (s *traversal) keepPreview(view Snapshot) {
	if len(s.previews) < previewDirectories {
		s.previews = append(s.previews, view)
		return
	}
	worst := 0
	for i := range s.previews {
		if rank(s.previews[i].Current, s.previews[worst].Current) > 0 {
			worst = i
		}
	}
	if rank(view.Current, s.previews[worst].Current) < 0 {
		s.previews[worst] = view
	}
}

func (s *traversal) adjustPreview(child, sub int, bytes uint64, add bool) {
	if sub < 0 {
		return
	}
	view := s.active
	if view == nil || view.Current.ID != s.snapshot.Children[child].ID {
		view = s.pinned[child]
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
		view.Current = s.snapshot.Children[child]
		s.keepPreview(*view)
	}
	for i := range s.previews {
		view := &s.previews[i]
		view.SurveyedAt = s.snapshot.SurveyedAt
		limitChildren(view, previewEntries)
		// The traversal ranks entries by name and size. Fill in their paths
		// only after both the entries and the directory have been retained.
		for j := range view.Children {
			child := &view.Children[j]
			child.Parent = view.Current.ID
			child.ID = view.Current.ID.child(child.Name)
		}
		orderChildren(view.Children)
	}
	slices.SortFunc(s.previews, func(a, b Snapshot) int { return cmp.Compare(a.Current.Name, b.Current.Name) })
	return s.previews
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
