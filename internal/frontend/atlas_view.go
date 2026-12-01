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
	if a.atlas == nil || a.target.Volume != "" {
		return
	}
	if len(a.atlas.rootQueue) != 0 {
		v := a.atlas.rootQueue[0]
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
	if progress != nil {
		markCanceled(progress)
		m.save(*progress)
		if r.kind == scan {
			old := a.selectedID()
			a.view = *progress
			a.restoreSelection(old)
		}
	} else if r.kind == scan && a.view.Current.State == backend.Scanning {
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

func (a *app) demoProvinces(v backend.Volume) {
	for i, child := range a.view.Children {
		if i >= 8 {
			break
		}
		if child.Kind == backend.Directory {
			a.atlas.save(backend.DemoScan(v, child.ID, a.mode))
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
		a.atlas.frame = a.atlas.build(a.volumes, a.target, a.view)
	}
	return a.atlas.frame
}

func (f *atlasFrame) picture(selected backend.ID) render.Map {
	m := render.Map{Bounds: f.fit, Sample: func(x, y int) uint8 {
		if x < 0 || y < 0 || x >= mapWidth || y >= mapHeight {
			return 0
		}
		if i := f.surface[y*mapWidth+x]; i != 0 {
			return f.land[i-1].color
		}
		return 0
	}}
	for p, color := range f.marks {
		m.Marks = append(m.Marks, render.MapMark{X: p % mapWidth, Y: p / mapWidth, Color: color})
	}
	sort.Slice(m.Marks, func(i, j int) bool {
		a, b := m.Marks[i], m.Marks[j]
		return a.Y*mapWidth+a.X < b.Y*mapWidth+b.X
	})
	for _, r := range f.land {
		if selected != (backend.ID{}) && r.id == selected {
			p := r.mark
			if p < 0 {
				p = r.center
			}
			if p >= 0 {
				m.Marks = append(m.Marks, render.MapMark{X: p % mapWidth, Y: p / mapWidth, Focus: true})
			}
			break
		}
	}
	return m
}

func (a *app) atlasRows(width, height int, phase int) []string {
	width-- // Leave the autowrap column untouched.
	if width <= 0 || height <= 0 {
		return nil
	}
	title := "KLI / MAP"
	if a.demo {
		title += "   SYNTHETIC DEMO"
	}
	if width < 40 || height < 10 {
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
	rows[0] = splitRow(title, area+" / "+string(m.options.Style)+" / "+algorithm, width)
	heading := "World"
	status := string(a.mode) + " file sizes"
	if a.target.Volume != "" {
		heading = a.heading(phase)
		status = a.view.Current.State.String() + " / " + status
		if a.busy() && (a.pending != nil && a.pending.kind != detail || a.result != nil && !a.discard && a.job.kind == scan) {
			status = "Surveying / " + string(a.mode)
		}
	} else if a.busy() {
		status = "Surveying local volumes"
		if a.job.kind == scanRoot && a.result != nil && !a.discard {
			status = "Surveying " + a.job.volume.Name
		}
	}
	if m.progress != nil {
		status += fmt.Sprintf(" / %d visited", m.progress.Visited)
	}
	rows[1] = splitRow(heading, status, width)
	line := "─"
	if m.options.Style == render.ASCII {
		line = "-"
	}
	rows[2], rows[height-4] = render.Styled("90", strings.Repeat(line, width)), render.Styled("90", strings.Repeat(line, width))
	f := a.atlasFrame()
	copy(rows[3:height-4], f.picture(a.selectedID()).Rows(width, height-7, m.options.Style))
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
	} else if width >= 76 {
		rows[height-2] = render.Styled("97", "Free") + "   " + render.Styled("91", "Terra Incognita") + "   " + render.Styled("90", "Unattributed / grouped") + "   * Small   " + render.Styled("96", "+ Selected")
	}
	selectKeys := "←/→ select"
	if m.options.Style == render.ASCII {
		selectKeys = "Left/Right select"
	}
	controls := selectKeys + "  Enter in  BS back  A area  S style  R scan  Esc stop  Q quit"
	if len([]rune(controls)) > width {
		controls = selectKeys + "  Enter in  BS back  Q quit"
	}
	rows[height-1] = render.Fit(controls, width)
	return rows
}

func splitRow(left, right string, width int) string {
	// The right label can contain a filesystem name while a scan runs.
	right, used := render.FitWidth(right, width/2)
	return render.Styled("1;36", render.Pad(left, width-used-2)) + "  " + right
}

func (a *app) atlasSelection() string {
	if a.file != nil {
		return a.selection()
	}
	if a.count() == 0 && a.target.Volume != "" && a.view.Current.State == backend.Complete {
		return "Empty directory"
	}
	if a.selectedID() == (backend.ID{}) {
		return ""
	}
	if a.target.Volume == "" {
		v := a.volumes[a.index]
		kind := "Continent"
		if v.Removable {
			kind = "Island"
		}
		if used, ok := v.Space.Used(); ok {
			return fmt.Sprintf("%s / %s   %s total   %s used   %s free", v.Name, kind, formatBytes(v.Space.Total), formatBytes(used), formatBytes(v.Space.Free))
		}
		return fmt.Sprintf("%s / %s   %s", v.Name, kind, describeVolume(v))
	}
	child := a.view.Children[a.index]
	size := ""
	if child.Bytes > 0 || child.State == backend.Complete {
		size = "   " + formatBytes(child.Bytes) + " measured"
	}
	return a.selection() + size
}

// Preview renders one synthetic frame without opening a terminal session.
func Preview(out io.Writer, width, height int, mode backend.SizeMode, options Options) error {
	a := app{mode: mode, demo: true, volumes: backend.DemoVolumes()}
	if !options.FileDemo {
		a.atlas = newAtlas(options)
		for _, v := range a.volumes {
			a.atlas.save(backend.DemoScan(v, v.Root(), mode))
		}
	}
	for _, row := range a.rows(width, height, 0) {
		if _, err := fmt.Fprintln(out, row+"\x1b[0m"); err != nil {
			return err
		}
	}
	return nil
}
