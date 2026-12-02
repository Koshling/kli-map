// Package backend discovers local volumes and measures filesystem metadata.
package backend

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

type SizeMode string

const (
	Logical   SizeMode = "logical"
	Allocated SizeMode = "allocated"
)

type Kind uint8

const (
	Directory Kind = iota
	File
	Link
	Mount
	Special
	Unknown
)

func (k Kind) String() string {
	return [...]string{"Directory", "File", "Link", "Mount boundary", "Special", "Unknown"}[k]
}

type State uint8

const (
	Unexplored State = iota
	Scanning
	Complete
	Partial
	Unavailable
	Canceled
	Excluded
)

func (s State) String() string {
	return [...]string{"Unexplored", "Scanning", "Complete", "Partial", "Terra Incognita", "Canceled", "Excluded"}[s]
}

type Capacity struct {
	Known, TotalMayReflectQuota bool
	Total, Free, Available      uint64
}

func (c Capacity) Used() (uint64, bool) {
	if !c.Known || c.TotalMayReflectQuota || c.Free > c.Total {
		return 0, false
	}
	return c.Total - c.Free, true
}

type Volume struct {
	ID, Name, Filesystem string
	Mounts               []string
	Removable            bool
	Space                Capacity
	spaceIssue           string
	root                 string
	mountID              int
	mountParameters      string
}

// SameMount compares identity and traversal metadata, ignoring usage counters.
func (v Volume) SameMount(other Volume) bool {
	return v.ID == other.ID && v.root == other.root && v.mountID == other.mountID &&
		v.mountParameters == other.mountParameters && v.Name == other.Name && v.Filesystem == other.Filesystem &&
		v.Removable == other.Removable && v.Space.Known == other.Space.Known && slices.Equal(v.Mounts, other.Mounts)
}

func (v Volume) Root() ID { return ID{Volume: v.ID} }

type ID struct {
	Volume string
	// Path is a slash-separated path relative to the selected volume root.
	Path string
}

func (id ID) Parent() ID {
	pos := strings.LastIndexByte(id.Path, '/')
	if pos < 0 {
		return ID{Volume: id.Volume}
	}
	return ID{Volume: id.Volume, Path: id.Path[:pos]}
}

func (id ID) child(name string) ID {
	if id.Path == "" {
		return ID{Volume: id.Volume, Path: name}
	}
	return ID{Volume: id.Volume, Path: id.Path + "/" + name}
}

type Territory struct {
	ID, Parent ID
	Name       string
	Kind       Kind
	State      State
	// Bytes is the contribution to this snapshot, after hard-link accounting.
	Bytes uint64
	// Shared is true for a file whose hard link is also represented elsewhere
	// in the current snapshot.
	Shared bool
}

type Snapshot struct {
	SurveyedAt                      time.Time
	ChildCount, UnavailableChildren int
	// LeafComplete allows reuse when no directory details or link reattribution are needed.
	LeafComplete bool
	Current      Territory
	Children     []Territory
	Mode         SizeMode
	Visited      uint64
	Issues       uint64
	Issue        string
	Synthetic    bool
	Cached       bool
	AccessDenied bool
	// Previews contains bounded, one-level summaries from the same survey.
	Previews []Snapshot
	Limited  bool
	Missing  bool
}

type Details struct {
	Territory
	Links             uint64
	Created, Modified time.Time
}

func (v Volume) SpaceIssue() string { return v.spaceIssue }

func (v Volume) territory(id ID) Territory {
	name := v.Name
	if id.Path != "" {
		name = id.Path[strings.LastIndexByte(id.Path, '/')+1:]
	}
	return Territory{ID: id, Parent: id.Parent(), Name: name, Kind: Directory}
}

func orderChildren(children []Territory) {
	sort.Slice(children, func(i, j int) bool {
		if children[i].Kind == Directory && children[j].Kind != Directory {
			return true
		}
		if children[j].Kind == Directory && children[i].Kind != Directory {
			return false
		}
		return children[i].Name < children[j].Name
	})
}

func validateTarget(v Volume, id ID, mode SizeMode) error {
	if id.Volume != v.ID || (mode != Logical && mode != Allocated) {
		return fmt.Errorf("invalid volume or size mode")
	}
	if id.Path != "" {
		for part := range strings.SplitSeq(id.Path, "/") {
			if part == "" || part == "." || part == ".." || strings.ContainsRune(part, 0) {
				return fmt.Errorf("invalid territory path")
			}
		}
	}
	return nil
}
