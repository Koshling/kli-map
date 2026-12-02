package backend

import "os"

const (
	previewDirectories = 12
	previewEntries     = 256
)

func (s *traversal) surveyPreview(dir *os.File, child int) error {
	parent := s.snapshot.Children[child]
	view := &Snapshot{Current: parent, Mode: s.snapshot.Mode}
	s.active = view
	err := s.each(dir, func(e entry) {
		s.sub = -1
		if len(view.Children) < previewEntries {
			s.sub = len(view.Children)
			view.Children = append(view.Children, Territory{
				ID: parent.ID.child(e.name), Parent: parent.ID, Name: e.name, Kind: e.kind,
			})
		} else {
			view.Limited = true
		}
		issues := s.snapshot.Issues
		kind, err := s.visit(dir, e, child, 2)
		if s.sub >= 0 {
			node := &view.Children[s.sub]
			node.Kind, node.State = kind, childState(kind, err, issues != s.snapshot.Issues, s.ctx.Err() != nil)
		}
	})
	s.active, s.sub = nil, -1
	s.keepPreview(child, view)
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
	if len(s.previews) == 0 {
		return nil
	}
	previews := make([]Snapshot, 0, len(s.previews))
	for i := range s.snapshot.Children {
		if view := s.previews[i]; view != nil {
			view.Current = s.snapshot.Children[i]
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
