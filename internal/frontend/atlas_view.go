package frontend

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"kli-map/internal/backend"
	"kli-map/internal/render"
)

func (a *app) nextRoot() {
	m := a.atlas
	if m == nil {
		return
	}
	if id := m.ui.refresh; id.Volume != "" && id == a.target {
		m.ui.refresh = backend.ID{}
		if v, ok := a.volume(id.Volume); ok {
			if id.Path == "" && m.rootWaiting(id) {
				a.pending = &request{kind: scanRoot, volume: v, id: id}
				return
			}
			if id.Path != "" {
				if view, ok := m.snapshot(id); ok && reusableLeaf(view) && !m.rootWaiting(v.Root()) {
					a.view = view
					m.save(view)
					a.showEmptyAtlas()
				} else {
					a.pending = &request{kind: scan, volume: v, id: id}
					return
				}
			}
		}
	}
	if len(m.rootQueue) != 0 {
		v := m.rootQueue[0]
		a.pending = &request{kind: scanRoot, volume: v, id: v.Root()}
	}
}

func (a *app) cancelAtlas() {
	m := a.atlas
	m.rootQueue = nil
	r := a.job
	progress := m.progress
	if a.pending != nil {
		r = *a.pending
		progress = nil
	}
	if r.kind != scan && r.kind != scanRoot {
		return
	}
	if cached := m.snapshots[r.id].Cached || r.id == a.target && a.view.Cached; cached && (progress == nil || !progress.AccessDenied) {
		return
	}
	if progress != nil {
		markCanceled(progress)
		m.save(*progress)
		if r.id.Path == "" && progress.AccessDenied {
			a.saveRoot(*progress)
		} else if progress.AccessDenied {
			a.invalidateRootEstimate(r.volume)
		}
		if r.id == a.target {
			old := a.selectedID()
			a.view = *progress
			a.restoreSelection(old)
		}
	} else if r.id == a.target && a.view.Current.State == backend.Scanning {
		markCanceled(&a.view)
		m.save(a.view)
	} else if _, shown := m.snapshots[r.id]; r.kind == scanRoot && !shown {
		m.save(backend.Snapshot{Current: backend.Territory{ID: r.id, State: backend.Canceled}, Mode: a.mode})
	}
}

func markCanceled(view *backend.Snapshot) {
	view.Current.State = backend.Canceled
	for i := range view.Children {
		if view.Children[i].State == backend.Scanning {
			view.Children[i].State = backend.Canceled
		}
	}
}

func (a *app) atlasKey(key rune) bool {
	m := a.atlas
	if m == nil {
		return false
	}
	switch key {
	case 'a', 'A':
		m.used = !m.used
		m.frame = nil
		m.pathDirty = true
	case 's', 'S':
		switch m.options.Style {
		case render.ASCII:
			m.options.Style = render.Braille
		case render.Braille:
			m.options.Style = render.HalfBlock
		default:
			m.options.Style = render.ASCII
		}
	default:
		return false
	}
	return true
}

func (a *app) atlasFrame() *atlasFrame {
	if a.atlas.frame == nil {
		if a.atlas.pathDirty {
			a.rebuildAtlasPath()
		}
		a.atlas.frame = a.atlas.build(a.volumes, a.target, a.view)
	}
	return a.atlas.frame
}

func (a *app) picture(f *atlasFrame) render.Map {
	index := func(x, y int) int {
		if x < 0 || y < 0 || x >= mapWidth || y >= mapHeight {
			return 0
		}
		return f.surface[y*mapWidth+x]
	}
	m := render.Map{Monochrome: a.atlas.options.NoColor, Bounds: f.fit, Region: index, Sample: func(x, y int) uint8 {
		i := index(x, y)
		if i == 0 {
			return 0
		}
		r := f.land[i-1]
		// In the rare case where all political colors are used by
		// neighbors, draw a thin boundary between the same-color owners.
		if r.kind == political && !a.atlas.options.NoColor {
			for _, n := range neighbors(y*mapWidth + x) {
				if n >= 0 {
					j := f.surface[n]
					if j > i && f.land[j-1].color == r.color && f.land[j-1].id != r.id {
						return 9
					}
				}
			}
		}
		return r.color
	}, Owner: func(x, y int) int {
		i := index(x, y)
		if i != 0 && f.land[i-1].id != a.target {
			return i
		}
		return 0
	}}
	volumes := make(map[string]string, len(a.volumes))
	for _, v := range a.volumes {
		volumes[v.ID] = v.Name
	}
	seen := make(map[backend.ID]bool)
	regions := make([]int, len(f.land))
	for i := range regions {
		regions[i] = i
	}
	sort.SliceStable(regions, func(i, j int) bool {
		return f.land[regions[i]].actual > f.land[regions[j]].actual
	})
	for _, i := range regions {
		r := f.land[i]
		if r.mark >= 0 {
			m.Marks = append(m.Marks, render.MapMark{X: r.mark % mapWidth, Y: r.mark / mapWidth, Color: f.marks[r.mark], Owner: i + 1})
		}
		if seen[r.id] || r.id == a.target || r.center < 0 || r.actual < 4 || r.color == 0 {
			continue
		}
		seen[r.id] = true
		name := volumes[r.id.Volume]
		if r.id.Path != "" {
			name = idName(r.id)
		}
		if r.file {
			name = "* " + name
		}
		m.Labels = append(m.Labels, render.MapLabel{Owner: i + 1, X: r.center % mapWidth, Y: r.center / mapWidth, Text: name})
	}
	return m
}

func (a *app) atlasRows(width, height int, phase int) []string {
	width, height = min(512, width-1), min(256, height) // Leave the autowrap column untouched.
	if width <= 0 || height <= 0 {
		return nil
	}
	title := "KLI / MAP"
	if a.demo {
		title += "   SYNTHETIC DEMO"
	}
	if width < 39 || height < 10 {
		a.atlas.ui.projection = nil
		return []string{render.Fit(title, width), render.Fit("Resize terminal   Q quit", width)}[:min(height, 2)]
	}
	m := a.atlas
	rows := make([]string, height)
	area, algorithm := "Capacity", "Growth"
	if m.used {
		area = "Occupied"
	}
	if m.options.Voronoi {
		algorithm = "Voronoi"
	}
	if a.demo && width/2-2 < len(title) {
		rows[0] = render.Styled("1;36", render.Fit(title, width))
	} else {
		rows[0] = splitRow(title, area+" / "+string(m.options.Style)+" / "+algorithm, width)
	}
	heading := "World"
	status := string(a.mode) + " file sizes"
	if a.target.Volume != "" {
		level := "Continent"
		if a.target.Path != "" {
			level = "Country"
			if strings.Contains(a.target.Path, "/") {
				level = "Region"
			}
		}
		if a.view.Cached {
			level += " / cached"
		}
		heading = level + " / " + a.heading(phase)
		status = a.view.Current.State.String() + " / " + status
		if !a.view.SurveyedAt.IsZero() {
			status += " / " + a.view.SurveyedAt.Local().Format("15:04:05")
		}
		if a.view.Limited {
			status = fmt.Sprintf("%d/%d shown, %d unavailable / %s", len(a.view.Children), a.view.ChildCount, a.view.UnavailableChildren, status)
		}
		job := a.job
		if a.pending != nil {
			job = *a.pending
		}
		switch {
		case a.busy() && job.kind == discover:
			status = "Discovering local volumes"
		case a.busy() && job.id == a.target && (job.kind == scan || job.kind == scanRoot):
			status = "Surveying / " + string(a.mode)
			if !a.view.SurveyedAt.IsZero() {
				status += " / showing " + a.view.SurveyedAt.Local().Format("15:04:05")
			}
		case m.ui.refresh == a.target:
			status = "Awaiting survey / " + string(a.mode)
		}
	} else {
		cached := 0
		for _, v := range a.volumes {
			if m.snapshots[v.Root()].Cached {
				cached++
			}
		}
		if cached > 0 {
			heading = fmt.Sprintf("World / %d cached", cached)
		}
		if a.busy() {
			status = "Surveying local volumes"
			if a.job.kind == scanRoot && a.result != nil && !a.discard {
				status = "Surveying " + a.job.volume.Name
			}
		}
	}
	if m.progress != nil && (a.target.Volume == "" || m.progress.Current.ID == a.target) {
		status += fmt.Sprintf(" / %d visited", m.progress.Visited)
	}
	rows[1] = splitRow(heading, status, width)
	line := "─"
	if m.options.Style == render.ASCII {
		line = "-"
	}
	rows[2], rows[height-4] = render.Styled("90", strings.Repeat(line, width)), render.Styled("90", strings.Repeat(line, width))
	f := a.atlasFrame()
	p := a.atlasProjection(width, height-7)
	u := &m.ui
	mapRows := p.Rows(u.x, u.y, a.landIndex(u.selected), m.options.Light)
	copy(rows[3:height-4], u.animate(mapRows))
	if f.fit.Width() == 0 {
		text := "No mounted local volumes"
		if a.busy() {
			text = "Discovering local volumes"
		}
		label := render.Fit(text, width)
		rows[height/2] = strings.Repeat(" ", max(0, (width-len(label))/2)) + render.Styled("90", label)
	}
	rows[height-3] = render.Styled("1", render.Fit(a.atlasSelection(), width))
	message := a.message
	if message == "" && a.target.Volume != "" {
		message = a.view.Issue
	}
	if message != "" {
		rows[height-2] = render.Styled("33", render.Fit(message, width))
	}
	controls := "Arrows move  +/- zoom  K info  / search  ? keys  Q quit"
	if width < len(controls) {
		controls = "Arrows  +/-  K info  / search  Q quit"
	}
	rows[height-1] = render.Fit(controls, width)
	if u.panel != panelNone {
		a.drawAtlasPanel(rows, width, phase)
	}
	return rows
}

func splitRow(left, right string, width int) string {
	// The right label can contain a filesystem name while a scan runs.
	right, used := render.FitWidth(right, width/2)
	return render.Styled("1;36", render.Pad(left, width-used-2)) + "  " + right
}

func (a *app) atlasSelection() string {
	if a.count() == 0 && a.target.Volume != "" && a.view.Current.State == backend.Complete && !a.view.Cached {
		return "Empty directory"
	}
	if a.selectedID() == (backend.ID{}) {
		return ""
	}
	id := a.selectedID()
	if id.Path == "" {
		v, _ := a.volume(id.Volume)
		kind := "Continent"
		if v.Removable {
			kind = "Island"
		}
		if used, ok := v.Space.Used(); ok {
			return fmt.Sprintf("%s / %s   %s total   %s used   %s free", v.Name, kind, formatBytes(v.Space.Total), formatBytes(used), formatBytes(v.Space.Free))
		}
		return fmt.Sprintf("%s / %s   %s", v.Name, kind, describeVolume(v))
	}
	child, ok := a.atlasTerritory(id)
	if !ok {
		return idName(id)
	}
	size := ""
	source := ""
	if view, _ := a.atlas.snapshot(id.Parent()); view.Cached {
		source = "   cached"
	}
	if child.Bytes > 0 || child.State == backend.Complete {
		size = "   " + formatBytes(child.Bytes) + " measured"
	}
	return fmt.Sprintf("%s   %s   %s%s%s", child.Name, child.Kind, child.State, source, size)
}

// Preview renders one synthetic frame without opening a terminal session.
func Preview(out io.Writer, width, height int, mode backend.SizeMode, options Options) error {
	return PreviewScene(out, width, height, mode, options, "world")
}

func PreviewScene(out io.Writer, width, height int, mode backend.SizeMode, options Options, scene string) error {
	a := app{mode: mode, demo: true, volumes: backend.DemoVolumes()}
	if options.FileDemo && scene != "world" {
		return fmt.Errorf("atlas preview scenes require map view")
	}
	if !options.FileDemo {
		options.NoAnimation = true
		a.atlas = newAtlas(options)
		for _, v := range a.volumes {
			a.atlas.save(backend.DemoScanAtlas(v, v.Root(), mode))
		}
		v := a.volumes[0]
		archive := backend.ID{Volume: v.ID, Path: "Archives"}
		switch scene {
		case "world":
		case "selection":
			a.atlas.ui.selected = archive
		case "info":
			a.atlas.ui.selected = archive
			a.atlas.ui.panel, a.atlas.ui.inspected = panelInfo, archive
		case "continent", "country", "region", "empty":
			a.target = v.Root()
			if scene == "country" {
				a.target = archive
			} else if scene == "region" {
				a.target.Path = "Archives/Atlas"
			} else if scene == "empty" {
				a.target.Path = "Empty"
			}
			a.view = backend.DemoScanAtlas(v, a.target, mode)
			a.atlas.save(a.view)
			a.atlas.pathDirty = true
			a.showEmptyAtlas()
		default:
			return fmt.Errorf("unknown preview scene %q", render.Fit(scene, 40))
		}
	}
	rows := a.rows(width, height, 0)
	reset := "\x1b[0m"
	if options.NoColor {
		render.WithoutColor(rows)
		reset = ""
	}
	for _, row := range rows {
		if _, err := fmt.Fprintln(out, row+reset); err != nil {
			return err
		}
	}
	return nil
}
