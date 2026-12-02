package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	directoryBatch   = 64
	maxDepth         = 256
	progressInterval = 180 * time.Millisecond
)

type fileID struct {
	device, low, high uint64
}

type entryInfo struct {
	kind              Kind
	bytes             uint64
	links             uint64
	id                fileID
	created, modified time.Time
}

type entry struct {
	name string
	kind Kind
}

type linkOwner struct {
	child, sub int
	bytes      uint64
}

type traversal struct {
	linkedEntry, linkedDirectory bool
	pinned                       map[int]*Snapshot
	ctx                          context.Context
	snapshot                     Snapshot
	files                        fileInspector
	publish                      func(Snapshot)
	next                         time.Time
	links                        map[fileID]linkOwner
	preview                      bool
	sub                          int
	active                       *Snapshot
	previews                     []Snapshot
}

// Scan measures a directory and its immediate children. Published snapshots
// are owned by the recipient. The caller controls cancellation and scheduling.
func Scan(ctx context.Context, volume Volume, target ID, mode SizeMode, publish func(Snapshot)) Snapshot {
	return scan(ctx, volume, target, mode, publish, false)
}

func ScanAtlas(ctx context.Context, volume Volume, target ID, mode SizeMode, publish func(Snapshot)) Snapshot {
	return scan(ctx, volume, target, mode, publish, true)
}

func scan(ctx context.Context, volume Volume, target ID, mode SizeMode, publish func(Snapshot), preview bool) Snapshot {
	s := traversal{
		ctx: ctx, publish: publish,
		snapshot: Snapshot{Current: volume.territory(target), Mode: mode},
		next:     time.Now().Add(progressInterval),
		preview:  preview, sub: -1,
	}
	if preview {
		s.pinned = make(map[int]*Snapshot)
	}
	s.snapshot.Current.State = Scanning
	if err := validateTarget(volume, target, mode); err != nil {
		s.fail(err)
		return s.snapshot
	}
	dir, err := openTarget(ctx, volume, target)
	if err != nil {
		s.fail(err)
		return s.snapshot
	}
	defer dir.Close()

	visitChild := func(index int) {
		node := &s.snapshot.Children[index]
		node.State = Scanning
		issues := s.snapshot.Issues
		kind, err := s.visit(dir, entry{name: node.Name, kind: node.Kind}, index, 1)
		node.Kind, node.State = kind, childState(kind, err, issues != s.snapshot.Issues, s.ctx.Err() != nil)
		if view := s.active; view != nil {
			view.Current = *node
			if s.linkedDirectory {
				s.pinned[index] = view
			} else {
				s.keepPreview(*view)
			}
			s.active = nil
		}
		if node.State == Unavailable {
			s.snapshot.UnavailableChildren++
		}
	}
	var stable entryHeap
	readErr := s.each(dir, func(e entry) {
		child := Territory{ID: target.child(e.name), Parent: target, Name: e.name, Kind: e.kind, State: Unexplored}
		if e.kind == Link || e.kind == Special {
			child.State = Excluded
		}
		s.snapshot.ChildCount++
		index := len(s.snapshot.Children)
		s.snapshot.Children = append(s.snapshot.Children, child)
		if preview {
			s.linkedEntry, s.linkedDirectory = false, false
			visitChild(index)
			if !s.linkedEntry && !s.linkedDirectory {
				stable.keep(&s.snapshot, index, 4096)
			}
		}
		s.progress()
	})
	s.next = time.Time{}
	for index := range s.snapshot.Children {
		if preview || ctx.Err() != nil {
			break
		}
		visitChild(index)
		s.progress()
	}
	switch {
	case ctx.Err() != nil:
		s.snapshot.Current.State = Canceled
	case readErr != nil && len(s.snapshot.Children) == 0:
		s.fail(readErr)
	case readErr != nil || s.snapshot.Issues != 0:
		if readErr != nil {
			s.problem(readErr)
		}
		s.snapshot.Current.State = Partial
	default:
		s.snapshot.Current.State = Complete
	}
	s.snapshot.SurveyedAt = time.Now()
	s.snapshot.Previews = s.finishPreviews()
	if preview {
		limitChildren(&s.snapshot, 4096)
	}
	orderChildren(s.snapshot.Children)
	return s.snapshot
}

func childState(kind Kind, err error, hadIssues, canceled bool) State {
	switch {
	case canceled:
		return Canceled
	case errors.Is(err, os.ErrPermission):
		return Unavailable
	case err != nil || hadIssues:
		return Partial
	case kind == Link || kind == Mount || kind == Special:
		return Excluded
	default:
		return Complete
	}
}

func (s *traversal) each(dir *os.File, visit func(entry)) error {
	for s.ctx.Err() == nil {
		entries, err := readEntries(dir)
		for _, e := range entries {
			if s.ctx.Err() != nil {
				return s.ctx.Err()
			}
			visit(e)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return s.ctx.Err()
}

func (s *traversal) visit(parent *os.File, e entry, child, depth int) (Kind, error) {
	s.snapshot.Visited++
	kind := e.kind
	if kind == Link || kind == Special {
		s.progress()
		return kind, nil
	}
	info, dir, err := s.files.inspect(parent, e.name, kind == Directory, s.snapshot.Mode, false)
	if err != nil {
		if errors.Is(err, errBoundary) {
			return Mount, nil
		}
		if info.kind != Unknown {
			kind = info.kind
		}
		s.problem(fmt.Errorf("%s: %w", e.name, err))
		s.progress()
		return kind, err
	}
	if dir == nil {
		if info.kind == File {
			if depth == 1 {
				s.snapshot.Children[child].Kind = File
			}
			s.addFile(child, info)
		}
		s.progress()
		return info.kind, nil
	}
	defer dir.Close()
	if depth == 1 {
		s.snapshot.Children[child].Kind = Directory
	}
	if depth >= maxDepth {
		err = fmt.Errorf("directory depth exceeds %d", maxDepth)
	} else {
		if depth == 1 && s.preview {
			err = s.surveyPreview(dir, child)
		} else {
			err = s.each(dir, func(e entry) { s.visit(dir, e, child, depth+1) })
		}
	}
	if err != nil && s.ctx.Err() == nil {
		s.problem(fmt.Errorf("%s: %w", e.name, err))
	}
	return Directory, err
}

func (s *traversal) addFile(child int, info entryInfo) {
	node := &s.snapshot.Children[child]
	if info.links > 1 {
		s.linkedEntry = true
		if s.links == nil {
			s.links = make(map[fileID]linkOwner)
		}
		if owner, ok := s.links[info.id]; ok {
			previous := &s.snapshot.Children[owner.child]
			if owner.child != child {
				if previous.Kind == File {
					previous.Shared = true
				}
				if node.Kind == File {
					node.Shared = true
				}
				// Choose the earliest immediate child's name, independently of
				// filesystem enumeration order. Links within that child tie.
				if node.Name < previous.Name {
					previous.Bytes -= owner.bytes
					node.Bytes += owner.bytes
					s.adjustPreview(owner.child, owner.sub, owner.bytes, false)
					s.adjustPreview(child, s.sub, owner.bytes, true)
					s.links[info.id] = linkOwner{child, s.sub, owner.bytes}
				}
			} else if s.active != nil && owner.sub != s.sub {
				if owner.sub >= 0 && s.sub >= 0 && s.active.Children[s.sub].Name < s.active.Children[owner.sub].Name {
					s.adjustPreview(child, owner.sub, owner.bytes, false)
					s.adjustPreview(child, s.sub, owner.bytes, true)
					s.links[info.id] = linkOwner{child, s.sub, owner.bytes}
				}
			}
			if owner.bytes != info.bytes {
				s.problem(errors.New("hard-linked file changed size during scan"))
			}
			return
		}
		if info.bytes <= math.MaxUint64-s.snapshot.Current.Bytes {
			s.links[info.id] = linkOwner{child, s.sub, info.bytes}
		}
	}
	if info.bytes > math.MaxUint64-s.snapshot.Current.Bytes {
		s.problem(errors.New("size exceeds uint64"))
		return
	}
	node.Bytes += info.bytes
	s.snapshot.Current.Bytes += info.bytes
	s.adjustPreview(child, s.sub, info.bytes, true)
}

func (s *traversal) progress() {
	if s.publish == nil || time.Now().Before(s.next) {
		return
	}
	copy := s.snapshot
	copy.Children = slices.Clone(copy.Children)
	s.publish(copy)
	s.next = time.Now().Add(progressInterval)
}

func (s *traversal) problem(err error) {
	s.snapshot.Issues++
	s.snapshot.AccessDenied = s.snapshot.AccessDenied || errors.Is(err, os.ErrPermission)
	if s.snapshot.Issue == "" {
		s.snapshot.Issue = err.Error()
	}
}

func (s *traversal) fail(err error) {
	if s.ctx.Err() != nil {
		s.snapshot.Current.State = Canceled
		return
	}
	s.problem(err)
	s.snapshot.Current.State = Unavailable
	s.snapshot.Missing = errors.Is(err, os.ErrNotExist)
}

var errBoundary = errors.New("mount boundary")

func openTarget(ctx context.Context, volume Volume, target ID) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if volume.root == "" {
		return nil, errors.New("volume has no accessible root")
	}
	dir, err := openRoot(volume)
	if err != nil || target.Path == "" {
		return dir, err
	}
	var files fileInspector
	for part := range strings.SplitSeq(target.Path, "/") {
		if err := ctx.Err(); err != nil {
			dir.Close()
			return nil, err
		}
		info, next, err := files.inspect(dir, part, true, Logical, false)
		dir.Close()
		if err != nil {
			return nil, err
		}
		if info.kind != Directory {
			return nil, errors.New("target is no longer a scannable directory")
		}
		dir = next
	}
	return dir, nil
}

// FindChildren reads names in one directory on explicit request. Only matching
// entries need metadata. Returned files have no attributed survey contribution.
func FindChildren(ctx context.Context, volume Volume, target ID, query string, limit int) ([]Territory, error) {
	if err := validateTarget(volume, target, Logical); err != nil {
		return nil, err
	}
	if query == "" || limit <= 0 {
		return nil, nil
	}
	dir, err := openTarget(ctx, volume, target)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	query = strings.ToLower(query)
	var hits []Territory
	var files fileInspector
	for ctx.Err() == nil {
		batch, readErr := readEntries(dir)
		for _, e := range batch {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !strings.Contains(strings.ToLower(e.name), query) {
				continue
			}
			node := Territory{ID: target.child(e.name), Parent: target, Name: e.name, Kind: e.kind}
			if e.kind == Link || e.kind == Special {
				node.State = Excluded
			} else {
				info, child, err := files.inspect(dir, e.name, e.kind == Directory, Logical, false)
				if child != nil {
					child.Close()
				}
				node.Kind = info.kind
				switch {
				case errors.Is(err, errBoundary):
					node.Kind, node.State = Mount, Excluded
				case err != nil:
					node.State = Unavailable
				case info.kind == Link || info.kind == Special:
					node.State = Excluded
				}
			}
			hits = append(hits, node)
			if len(hits) == limit {
				return hits, nil
			}
		}
		if errors.Is(readErr, io.EOF) {
			return hits, nil
		}
		if readErr != nil {
			return hits, readErr
		}
	}
	return nil, ctx.Err()
}

// Detail reads the selected file's size before hard-link attribution.
func Detail(ctx context.Context, volume Volume, target ID, mode SizeMode) (Details, error) {
	if err := validateTarget(volume, target, mode); err != nil {
		return Details{}, err
	}
	if target.Path == "" {
		return Details{}, errors.New("file territory required")
	}
	node := volume.territory(target)
	parent, err := openTarget(ctx, volume, target.Parent())
	if err != nil {
		return Details{}, err
	}
	defer parent.Close()
	if err := ctx.Err(); err != nil {
		return Details{}, err
	}
	var files fileInspector
	info, dir, err := files.inspect(parent, node.Name, false, mode, true)
	if dir != nil {
		dir.Close()
	}
	if err != nil {
		return Details{}, err
	}
	if info.kind != File {
		return Details{}, errors.New("target is no longer a regular file")
	}
	node.Kind, node.State, node.Bytes = File, Complete, info.bytes
	return Details{Territory: node, Links: info.links, Created: info.created, Modified: info.modified}, nil
}

func DirectoryDetail(ctx context.Context, volume Volume, target ID, mode SizeMode) (Details, error) {
	if err := validateTarget(volume, target, mode); err != nil {
		return Details{}, err
	}
	dir, err := openTarget(ctx, volume, target)
	if err != nil {
		return Details{}, err
	}
	defer dir.Close()
	created, modified, err := directoryTimes(dir)
	return Details{Territory: volume.territory(target), Created: created, Modified: modified}, err
}
