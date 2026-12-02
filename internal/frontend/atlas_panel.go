package frontend

import (
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"kli-map/internal/backend"
	"kli-map/internal/render"
)

func (a *app) openInspector(id backend.ID) {
	u := &a.atlas.ui
	u.oldMap = nil
	u.panel, u.inspected, u.scroll = panelInfo, id, 0
	u.infoLines = nil
	a.file = nil
	node, ok := a.atlasTerritory(id)
	if !ok || id.Path == "" || a.busy() || node.State == backend.Unavailable || node.State == backend.Excluded {
		return
	}
	v, ok := a.volume(id.Volume)
	if ok && (node.Kind == backend.File || node.Kind == backend.Directory) {
		a.queue(request{kind: detail, volume: v, id: id, directory: node.Kind == backend.Directory})
	}
}

func (a *app) inspectorLines() []string {
	id := a.atlas.ui.inspected
	if id.Volume == "" {
		if a.atlas.options.NoColor {
			surface := ". free   ? unknown   , unattributed   ; grouped"
			if a.atlas.options.Style == "braille" {
				surface = "⠉ free   ⣛ unknown   ⠒ unattributed   ⠳ grouped"
			}
			return []string{"Political atlas", surface, "Textures mark land; blank cells are water", "Boundary lines separate neighboring territories", "* file label or locator   # shared locator   + cursor", "File measurement: " + string(a.mode)}
		}
		free := "White land: confirmed free space"
		if a.atlas.options.Light {
			free = "Black land: confirmed free space"
		}
		return []string{
			"Political atlas", "Colors mark political territories", free,
			"Red: Terra Incognita · Gray: unattributed · Silver: grouped measured", "Terminal background: water",
			"* file label or locator   # shared locator   + cursor", "N lists numbered labels",
			"File measurement: " + string(a.mode),
		}
	}
	if id.Path == "" {
		v, ok := a.volume(id.Volume)
		if !ok {
			return []string{"Volume no longer available"}
		}
		lines := []string{v.Name, "Volume: " + v.ID, "Mounts: " + strings.Join(v.Mounts, ", ")}
		if v.Filesystem != "" {
			lines = append(lines, "Filesystem: "+v.Filesystem)
		}
		if v.Removable {
			lines = append(lines, "Removable island")
		}
		if v.Space.Known {
			suffix := ""
			if v.Space.TotalMayReflectQuota {
				suffix = " (reported, may reflect quota)"
			}
			lines = append(lines, "Capacity: "+formatBytes(v.Space.Total)+suffix, "Free: "+formatBytes(v.Space.Free))
			if v.Space.Free != v.Space.Available {
				lines = append(lines, "Available: "+formatBytes(v.Space.Available))
			}
		}
		if n, ok := v.Space.Used(); ok {
			lines = append(lines, "Occupied: "+formatBytes(n))
		} else {
			lines = append(lines, "Occupied space unavailable")
		}
		if node, ok := a.atlasTerritory(id); ok {
			lines = append(lines, "Survey: "+node.State.String())
		}
		if view, ok := a.atlas.snapshot(id); ok && !view.SurveyedAt.IsZero() {
			label := "Last survey: "
			if view.Cached {
				label = "Cached survey, unconfirmed: "
			}
			lines = append(lines, label+detailDate(view.SurveyedAt))
		}
		if a.atlas.rootWaiting(id) {
			lines = append(lines, "Awaiting updated survey")
		}
		return lines
	}
	node, ok := a.atlasTerritory(id)
	if !ok {
		return []string{idName(id), id.Path, "Metadata unavailable"}
	}
	lines := []string{node.Name, id.Path, node.Kind.String() + " / " + node.State.String()}
	if parent, _ := a.atlas.snapshot(id.Parent()); parent.Cached {
		lines = append(lines, "Cached survey, unconfirmed: "+detailDate(parent.SurveyedAt))
	}
	if node.Bytes != 0 || node.State == backend.Complete {
		lines = append(lines, "Survey contribution: "+formatBytes(node.Bytes)+" "+string(a.mode))
	} else {
		lines = append(lines, "Measured size unavailable")
	}
	if node.Kind == backend.File {
		if extension := path.Ext(node.Name); extension != "" {
			lines = append(lines, "Extension: "+extension)
		}
	}
	if view, ok := a.atlas.snapshot(id); ok && viewSeen(view) {
		var files, dirs int
		extensions := make(map[string]int)
		for _, child := range view.Children {
			switch child.Kind {
			case backend.File:
				files++
				if ext := path.Ext(child.Name); ext != "" && files <= 1024 {
					extensions[strings.ToLower(ext)]++
				}
			case backend.Directory:
				dirs++
			}
		}
		lines = append(lines, fmt.Sprintf("Discovered children: %d / retained: %d", view.ChildCount, len(view.Children)), fmt.Sprintf("Retained sample: %d files, %d directories", files, dirs))
		if view.UnavailableChildren > 0 {
			lines = append(lines, fmt.Sprintf("Inaccessible children: %d (size unknown)", view.UnavailableChildren))
		}
		if len(extensions) != 0 {
			names := make([]string, 0, len(extensions))
			for name := range extensions {
				names = append(names, name)
			}
			sort.Slice(names, func(i, j int) bool {
				if extensions[names[i]] != extensions[names[j]] {
					return extensions[names[i]] > extensions[names[j]]
				}
				return names[i] < names[j]
			})
			label := "Extensions in retained files: "
			if files > 1024 {
				label = "Extensions in first 1024 retained files: "
			}
			lines = append(lines, label+strings.Join(names[:min(len(names), 5)], ", "))
		}
	}
	if file := a.file; file != nil && file.ID == id {
		if file.Kind == backend.File {
			lines = append(lines, "File size: "+formatBytes(file.Bytes)+" "+string(a.mode), fmt.Sprintf("Hard links: %d", file.Links))
		}
		lines = append(lines, "Created: "+detailDate(file.Created), "Modified: "+detailDate(file.Modified))
	} else if a.job.kind == detail && a.job.id == id && a.busy() || a.pending != nil && a.pending.kind == detail && a.pending.id == id {
		lines = append(lines, "Reading metadata…")
	}
	if a.message != "" {
		lines = append(lines, a.message)
	}
	return lines
}

func detailDate(t time.Time) string {
	if t.IsZero() {
		return "unavailable"
	}
	return t.Format(time.RFC3339)
}

const searchLimit = 32

func (a *app) canFindChildren() bool {
	return !a.demo && a.target.Volume != "" && a.view.Limited && a.atlas.ui.query != ""
}

func (a *app) searchAtlas() {
	u := &a.atlas.ui
	u.searched = false
	clear(u.results)
	u.results = u.results[:0]
	query := strings.ToLower(u.query)
	if query == "" {
		return
	}
	add := func(node backend.Territory) {
		if strings.Contains(strings.ToLower(node.Name), query) && !slices.ContainsFunc(u.results, func(hit backend.Territory) bool { return hit.ID == node.ID }) {
			u.results = append(u.results, node)
		}
	}
	for _, v := range a.volumes {
		add(backend.Territory{ID: v.Root(), Name: v.Name, Kind: backend.Directory})
		if len(u.results) >= searchLimit {
			return
		}
	}
	ids := make([]backend.ID, 0, len(a.atlas.snapshots))
	for id := range a.atlas.snapshots {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return idLess(ids[i], ids[j]) })
	search := func(view backend.Snapshot) bool {
		for _, node := range view.Children {
			add(node)
			if len(u.results) >= searchLimit {
				return true
			}
		}
		return false
	}
	for _, id := range ids {
		view := a.atlas.snapshots[id]
		if search(view) || slices.ContainsFunc(view.Previews, func(preview backend.Snapshot) bool {
			add(preview.Current)
			return len(u.results) >= searchLimit || search(preview)
		}) {
			return
		}
	}
}

func (a *app) drawAtlasPanel(rows []string, width, phase int) {
	u := &a.atlas.ui
	var lines []string
	box := min(width-4, 76)
	available := len(rows) - 7
	switch u.panel {
	case panelInfo:
		if u.infoLines == nil {
			u.infoLines = a.inspectorLines()
		}
		body := u.infoLines
		if len(body) > available-2 {
			start := min(u.scroll, max(0, len(body)-available+2))
			end := min(len(body), start+max(1, available-2))
			lines = append([]string{"Territory"}, body[start:end]...)
			lines = append(lines, "Up/Down scroll   Esc close")
		} else {
			lines = append([]string{"Territory"}, body...)
			lines = append(lines, "Esc close")
		}
	case panelSearch:
		lines = []string{"Search surveyed names", "/ " + u.query}
		if len(u.results) == 0 && u.query != "" {
			if u.searched {
				lines = append(lines, "No matching children")
			} else {
				lines = append(lines, "No known matches")
			}
		}
		page := max(1, available-4)
		start := u.choice / page * page
		for i := start; i < min(len(u.results), start+page); i++ {
			cursor := "  "
			if i == u.choice {
				cursor = "> "
			}
			node := u.results[i]
			name := node.ID.Path
			if name == "" {
				name = node.Name
			}
			lines = append(lines, cursor+name+"  ["+node.ID.Volume+"]")
		}
		if len(u.results) == searchLimit {
			lines = append(lines, "Showing up to 32 matches")
		}
		if a.canFindChildren() {
			lines = append(lines, "Tab: search immediate children on disk")
		}
		lines = append(lines, "Up/Down choose   Enter go   Esc close")
	case panelSeed:
		lines = []string{"World seed", u.query, "Enter apply   N randomize   Backspace edit   Esc close"}
		if a.message != "" {
			lines = append(lines, a.message)
		}
	case panelNumbers:
		lines = []string{"Numbered labels"}
		if u.projection != nil {
			for i, r := range u.frame.land {
				if number := u.projection.Numbers[i+1]; number != "" {
					node, _ := a.atlasTerritory(r.id)
					name := node.Name
					if r.file {
						name = "* " + name
					}
					lines = append(lines, number+"  "+name)
				}
			}
		}
		if len(lines) == 1 {
			lines = append(lines, "No numbered labels on this map")
		}
		if len(lines) > available {
			start := min(u.scroll, len(lines)-available+1)
			lines = append([]string{lines[0]}, lines[1+start:min(len(lines), start+available-1)]...)
			lines = append(lines, "Up/Down scroll   Esc close")
		}
	case panelHelp:
		lines = []string{
			"Atlas controls", "Arrows / mouse hover: move and select",
			"Tab: cycle objects at the cursor", "Left click / Enter / + / wheel up: enter territory",
			"Backspace / - / wheel down: go back", "K / right click: information or map legend",
			"/ search   A area   S graphics   G seed   N numbers", "R refresh   Esc close or cancel   Q quit",
		}
	case panelEmpty:
		poses := [...]string{"\\ /\\_/\\", "  /\\_/\\ /", "\\ /\\_/\\ /", "  /\\_/\\"}
		if a.atlas.options.NoAnimation {
			phase = 0
		}
		lines = []string{"Empty directory", "", poses[phase%len(poses)], "  ( o.o )", "   > ^ <", "", "Esc close   Enter go back"}
	}
	if len(lines) > available {
		lines = lines[:available]
	}
	top := max(3, (len(rows)-len(lines))/2)
	left := (width - box) / 2
	for i, line := range lines {
		code := "37;40"
		if a.atlas.options.Light {
			code = "30;107"
		}
		if i == 0 {
			code = "1;30;106"
		}
		rows[top+i] = strings.Repeat(" ", left) + render.Styled(code, " "+render.Pad(line, box-2)+" ")
	}
}
