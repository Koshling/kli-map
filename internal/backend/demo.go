package backend

import (
	"fmt"
	"strings"
)

const mib = 1024 * 1024

type demoNode struct {
	name     string
	kind     Kind
	state    State
	bytes    uint64
	children []demoNode
}

var demoTrees = [][]demoNode{
	{
		{"Archives", Directory, Complete, 480 * mib, []demoNode{
			{"Atlas", Directory, Complete, 480 * mib, []demoNode{{"maps.bin", File, Complete, 480 * mib, nil}}},
		}},
		{"Empty", Directory, Complete, 0, nil},
		{"Мастерская", Directory, Complete, 200 * mib, []demoNode{
			{"写真", Directory, Complete, 100 * mib, []demoNode{{"海.png", File, Complete, 100 * mib, nil}}},
			{"notes.txt", File, Complete, 100 * mib, nil},
		}},
		{"Sealed", Directory, Unavailable, 0, nil},
		{"Legacy", Link, Excluded, 0, nil},
	},
	{
		{"Fieldwork", Directory, Complete, 128 * mib, []demoNode{{"survey.bin", File, Complete, 128 * mib, nil}}},
		{"readme.txt", File, Complete, 324, nil},
	},
}

func DemoVolumes() []Volume {
	return []Volume{
		{ID: "demo-0", Name: "Mainland", Filesystem: "Synthetic FS", Mounts: []string{"/demo/main"}, Space: Capacity{Known: true, Total: 1024 * mib, Free: 312 * mib, Available: 312 * mib}},
		{ID: "demo-1", Name: "Island", Filesystem: "Synthetic FS", Mounts: []string{"/demo/island"}, Removable: true, Space: Capacity{Known: true, Total: 512 * mib, Free: 370 * mib, Available: 370 * mib}},
	}
}

func DemoScan(v Volume, target ID, mode SizeMode) Snapshot {
	out := Snapshot{Current: v.territory(target), Mode: mode, Synthetic: true}
	n, err := demoTarget(v, target, mode)
	if err != nil || n.kind != Directory {
		out.Current.State, out.Issues, out.Issue = Unavailable, 1, "Synthetic directory unavailable"
		return out
	}
	out.Current.State, out.Current.Bytes = n.state, n.bytes
	for _, child := range n.children {
		out.Children = append(out.Children, Territory{
			ID: target.child(child.name), Parent: target, Name: child.name, Kind: child.kind, State: child.state, Bytes: child.bytes,
		})
	}
	out.ChildCount = len(out.Children)
	for _, child := range out.Children {
		if child.State == Unavailable {
			out.UnavailableChildren++
		}
	}
	out.Visited = uint64(len(out.Children))
	if n.state == Partial || n.state == Unavailable {
		out.Issues, out.Issue = 1, "Simulated access denied"
	}
	orderChildren(out.Children)
	return out
}

func DemoDetail(v Volume, target ID, mode SizeMode) (Details, error) {
	n, err := demoTarget(v, target, mode)
	if err != nil || n.kind != File {
		return Details{}, fmt.Errorf("synthetic file unavailable")
	}
	return Details{Territory: Territory{
		ID: target, Parent: target.Parent(), Name: n.name, Kind: File, State: Complete, Bytes: n.bytes,
	}, Links: 1}, nil
}

func demoTarget(v Volume, target ID, mode SizeMode) (demoNode, error) {
	if err := validateTarget(v, target, mode); err != nil {
		return demoNode{}, err
	}
	for i, volume := range DemoVolumes() {
		if volume.ID != v.ID {
			continue
		}
		n := demoNode{name: v.Name, children: demoTrees[i], state: Complete}
		for _, child := range n.children {
			n.bytes += child.bytes
			if child.state == Unavailable {
				n.state = Partial
			}
		}
		if target.Path == "" {
			return n, nil
		}
		for part := range strings.SplitSeq(target.Path, "/") {
			found := false
			for _, child := range n.children {
				if child.name == part {
					n, found = child, true
					break
				}
			}
			if !found {
				return demoNode{}, fmt.Errorf("unknown synthetic territory")
			}
		}
		return n, nil
	}
	return demoNode{}, fmt.Errorf("unknown synthetic volume")
}
