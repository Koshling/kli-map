package frontend

import (
	"crypto/rand"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"kli-map/internal/backend"
	"kli-map/internal/render"
	"kli-map/internal/terminal"
)

type atlasPanel uint8

const (
	panelNone atlasPanel = iota
	panelInfo
	panelSearch
	panelSeed
	panelNumbers
	panelHelp
	panelEmpty
)

type atlasUI struct {
	frame      *atlasFrame
	projection *render.Projection
	style      render.MapStyle
	x, y       int
	selected   backend.ID
	panel      atlasPanel
	query      string
	results    []backend.Territory
	choice     int
	searched   bool
	found      backend.Territory
	scroll     int
	inspected  backend.ID
	infoLines  []string
	lastMap    []string
	oldMap     []string
	transition time.Time
	refresh    backend.ID
}

func idName(id backend.ID) string {
	return id.Path[strings.LastIndexByte(id.Path, '/')+1:]
}

func (m *atlasState) snapshot(id backend.ID) (backend.Snapshot, bool) {
	if view, ok := m.snapshots[id]; ok {
		return view, true
	}
	if id.Path != "" {
		for _, view := range m.snapshots[id.Parent()].Previews {
			if view.Current.ID == id {
				return view, true
			}
		}
	}
	return backend.Snapshot{}, false
}

func (a *app) atlasTerritory(id backend.ID) (backend.Territory, bool) {
	if v, ok := a.volume(id.Volume); ok && id.Path == "" {
		view, _ := a.atlas.snapshot(id)
		return backend.Territory{ID: id, Name: v.Name, Kind: backend.Directory, State: view.Current.State}, true
	}
	if view, ok := a.atlas.snapshot(id.Parent()); ok {
		for _, child := range view.Children {
			if child.ID == id {
				return child, true
			}
		}
	}
	if view, ok := a.atlas.snapshot(id); ok {
		return view.Current, true
	}
	if node := a.atlas.ui.found; node.ID == id && id.Volume != "" {
		return node, true
	}
	return backend.Territory{}, false
}

func (a *app) rebuildAtlasPath() {
	m := a.atlas
	m.pathDirty, m.path = false, nil
	if a.target == (backend.ID{}) {
		return
	}
	var ancestry []backend.ID
	for id := a.target; ; id = id.Parent() {
		ancestry = append(ancestry, id)
		if id.Path == "" {
			break
		}
	}
	slices.Reverse(ancestry)
	parent := backend.ID{}
	var view backend.Snapshot
	for _, id := range ancestry {
		frame := m.build(a.volumes, parent, view)
		m.descend(frame, id)
		parent = id
		view, _ = m.snapshot(id)
		view.Current.ID = id
	}
}

func (m *atlasState) descend(frame *atlasFrame, id backend.ID) {
	shape, ok := frame.groups[id]
	if !ok && len(m.path) > 0 {
		// A bounded parent snapshot may lack a child polygon. Explore inside
		// the nearest known silhouette until a more detailed shape is available.
		m.path = append(m.path, m.path[len(m.path)-1])
		return
	}
	m.path = append(m.path, enlarged(shape))
}

func (a *app) landIndex(id backend.ID) int {
	best, area := 0, -1
	if id.Volume != "" {
		for i, r := range a.atlasFrame().land {
			if r.id == id && (r.color != 0 || r.mark >= 0) && r.actual > area {
				best, area = i+1, r.actual
			}
		}
	}
	return best
}

func (a *app) atlasProjection(width, height int) *render.Projection {
	m := a.atlas
	u := &m.ui
	frame := a.atlasFrame()
	old := u.projection
	if old != nil && u.frame == frame && u.style == m.options.Style && old.Width == width && old.Height == height {
		return old
	}
	u.frame, u.style = frame, m.options.Style
	u.projection = a.picture(frame).Project(width, height, u.style, a.landIndex(u.selected))
	oldX, oldY := u.x, u.y
	u.x, u.y = width/2, height/2
	if old != nil && old.Width > 0 && old.Height > 0 {
		u.x = min(width-1, oldCoordinate(old.Width, width, oldX))
		u.y = min(height-1, oldCoordinate(old.Height, height, oldY))
		if old.Width != width || old.Height != height {
			u.oldMap = nil
		}
	}
	if u.selected.Volume == "" {
		a.aim(u.x, u.y, false)
	} else if !a.placeCursor(u.selected) {
		u.selected = backend.ID{}
	}
	return u.projection
}

func oldCoordinate(from, to, p int) int { return max(0, p*to/from) }

func (a *app) placeCursor(id backend.ID) bool {
	u := &a.atlas.ui
	if u.projection == nil {
		return false
	}
	f := a.atlasFrame()
	for i, r := range f.land {
		if r.id != id || r.color == 0 && r.mark < 0 || r.actual == 0 && r.mark < 0 {
			continue
		}
		point := r.mark
		if point < 0 {
			point = r.center
		}
		if point >= 0 {
			x, y := u.projection.Point(point%mapWidth, point/mapWidth)
			var buffer [16]int
			if slices.Contains(u.projection.Hits(x, y, buffer[:0]), i+1) {
				u.setCursor(x, y, id)
				return true
			}
		}
		if x, y, ok := u.projection.First(i + 1); ok {
			u.setCursor(x, y, id)
			return true
		}
	}
	return false
}

func (u *atlasUI) setCursor(x, y int, id backend.ID) bool {
	changed := u.x != x || u.y != y || u.selected != id
	u.x, u.y, u.selected = x, y, id
	return changed
}

func (a *app) aim(x, y int, cycle bool) bool {
	u := &a.atlas.ui
	if u.projection == nil {
		return false
	}
	var buffer [16]int
	hits := u.projection.Hits(x, y, buffer[:0])
	id := backend.ID{}
	if len(hits) > 0 {
		id = u.frame.land[hits[0]-1].id
		if cycle && u.x == x && u.y == y && len(hits) > 1 {
			for i, hit := range hits {
				if u.frame.land[hit-1].id == u.selected {
					for j := 1; j < len(hits); j++ {
						next := u.frame.land[hits[(i+j)%len(hits)]-1].id
						if next != u.selected {
							id = next
							break
						}
					}
					break
				}
			}
		}
	}
	return u.setCursor(x, y, id)
}

func (a *app) pointer(e terminal.Event) bool {
	if a.atlas == nil || a.atlas.ui.panel != panelNone {
		return false
	}
	p := a.atlas.ui.projection
	if p == nil || e.X < 0 || e.X >= p.Width || e.Y < 3 || e.Y >= 3+p.Height {
		return false
	}
	a.atlas.ui.oldMap = nil
	switch e.Pointer {
	case terminal.ZoomOut:
		return a.atlasNavigateBack()
	case terminal.Select, terminal.ZoomIn:
		a.aim(e.X, e.Y-3, false)
		return a.enterAtlas() || a.atlas.ui.projection != nil
	case terminal.Inspect:
		a.aim(e.X, e.Y-3, false)
		a.openInspector(a.selectedID())
		return true
	default:
		return a.aim(e.X, e.Y-3, false)
	}
}

func (a *app) atlasInput(key rune) bool {
	m := a.atlas
	u := &m.ui
	if u.panel != panelNone {
		return a.panelInput(key)
	}
	u.oldMap = nil
	switch key {
	case terminal.Left, terminal.Right, terminal.Up, terminal.Down:
		if p := u.projection; p != nil {
			x, y := u.x, u.y
			switch key {
			case terminal.Left:
				x--
			case terminal.Right:
				x++
			case terminal.Up:
				y--
			case terminal.Down:
				y++
			}
			return a.aim(min(max(x, 0), p.Width-1), min(max(y, 0), p.Height-1), false)
		}
	case '\t':
		return a.aim(u.x, u.y, true)
	case '\r', '\n', '+', '=':
		return a.enterAtlas()
	case 8, 127, '-':
		return a.atlasNavigateBack()
	case 27:
		if a.busy() || len(m.rootQueue) > 0 {
			a.cancelAtlas()
			a.stop()
			u.refresh = backend.ID{}
			a.message = "Canceled"
			return true
		}
		return a.atlasNavigateBack()
	case 'r', 'R':
		u.refresh = backend.ID{}
		a.queue(request{kind: discover})
		return true
	case 'k', 'K':
		a.openInspector(a.selectedID())
		return true
	case '/':
		u.panel, u.query, u.choice = panelSearch, "", 0
		a.searchAtlas()
		return true
	case 'g', 'G':
		u.panel, u.query = panelSeed, strconv.FormatUint(m.options.Seed, 10)
		return true
	case 'n', 'N':
		u.panel, u.scroll = panelNumbers, 0
		return true
	case '?':
		u.panel = panelHelp
		return true
	default:
		return a.atlasKey(key)
	}
	return false
}

func (a *app) enterAtlas() bool {
	id := a.selectedID()
	node, ok := a.atlasTerritory(id)
	if !ok {
		return false
	}
	if node.Kind != backend.Directory || node.State == backend.Unavailable {
		a.openInspector(id)
		return true
	}
	return a.navigateAtlas(id, backend.ID{})
}

func (a *app) navigateAtlas(id, focus backend.ID) bool {
	m := a.atlas
	v, ok := a.volume(id.Volume)
	if !ok || id == a.target {
		return false
	}
	m.ui.beginTransition(m.options.NoAnimation)
	m.ui.refresh = backend.ID{}
	switch {
	case a.target.Volume != "" && a.target.Parent() == id && len(m.path) > 1 && !m.pathDirty:
		m.path = m.path[:len(m.path)-1]
	case (id.Path != "" && id.Parent() == a.target || id.Path == "" && a.target.Volume == "") && !m.pathDirty:
		m.descend(a.atlasFrame(), id)
	default:
		m.pathDirty = true
	}
	m.frame = nil
	m.ui.selected = focus
	a.open(v, id)
	if !a.busy() {
		a.nextRoot()
	}
	a.showEmptyAtlas()
	return true
}

func (a *app) atlasNavigateBack() bool {
	old := a.target
	if old.Volume == "" {
		return false
	}
	if old.Path != "" {
		return a.navigateAtlas(old.Parent(), old)
	}
	m := a.atlas
	m.ui.beginTransition(m.options.NoAnimation)
	m.ui.refresh = backend.ID{}
	m.ui.selected = old
	a.stopNavigationJob()
	a.target, a.view, a.file, a.message = backend.ID{}, backend.Snapshot{}, nil, ""
	m.path, m.frame = nil, nil
	if !a.busy() {
		a.nextRoot()
	}
	return true
}

func (a *app) showEmptyAtlas() {
	if a.target.Path != "" && a.view.Current.State == backend.Complete && !a.view.Cached && !a.view.Limited && len(a.view.Children) == 0 {
		a.atlas.ui.panel = panelEmpty
		a.atlas.ui.oldMap = nil
	}
}

func (u *atlasUI) beginTransition(disabled bool) {
	if !disabled {
		u.oldMap, u.transition = u.lastMap, time.Now()
	}
}

func (u *atlasUI) animate(rows []string) []string {
	u.lastMap = rows
	const duration = 160 * time.Millisecond
	elapsed := time.Since(u.transition)
	if len(u.oldMap) != len(rows) || elapsed >= duration {
		u.oldMap = nil
		return rows
	}
	revealed := int(elapsed * time.Duration(len(rows)) / duration)
	first, end := (len(rows)-revealed)/2, (len(rows)+revealed)/2
	frame := slices.Clone(rows)
	copy(frame[:first], u.oldMap[:first])
	copy(frame[end:], u.oldMap[end:])
	return frame
}

func (a *app) panelInput(key rune) bool {
	u := &a.atlas.ui
	if key == 27 || u.panel != panelSeed && u.panel != panelSearch && (key == 8 || key == 127 || key == 'k' || key == 'K') {
		if u.panel == panelSearch && (a.pending != nil && a.pending.kind == findChildren || a.result != nil && a.job.kind == findChildren) {
			a.stop()
			a.nextRoot()
		}
		u.panel = panelNone
		u.infoLines = nil
		return true
	}
	switch u.panel {
	case panelInfo, panelNumbers:
		if key == terminal.Up {
			u.scroll = max(0, u.scroll-1)
			return true
		}
		if key == terminal.Down {
			u.scroll++
			return true
		}
	case panelSearch:
		switch key {
		case '\t':
			if !a.canFindChildren() {
				return false
			}
			if a.busy() {
				a.message = "Wait for the survey or cancel it first"
				return true
			}
			v, _ := a.volume(a.target.Volume)
			a.queue(request{kind: findChildren, id: a.target, volume: v, query: u.query})
			u.searched = false

		case terminal.Up:
			u.choice = max(0, u.choice-1)
		case terminal.Down:
			u.choice = min(u.choice+1, max(0, len(u.results)-1))
		case '\r', '\n':
			if u.choice < len(u.results) {
				node := u.results[u.choice]
				u.found = node
				u.panel = panelNone
				if node.Kind == backend.Directory && node.State != backend.Unavailable {
					a.navigateAtlas(node.ID, backend.ID{})
				} else if !a.navigateAtlas(node.Parent, node.ID) {
					a.placeCursor(node.ID)
					a.openInspector(node.ID)
				} else {
					a.openInspector(node.ID)
				}
			}
		default:
			u.query = editText(u.query, key, 256)
			u.choice = 0
			a.searchAtlas()
		}
		return true
	case panelSeed:
		switch key {
		case '\r', '\n':
			seed, err := strconv.ParseUint(u.query, 10, 64)
			if err != nil {
				a.message = "Enter an unsigned 64-bit number"
				return true
			}
			a.setSeed(seed)
		case 'n', 'N':
			var bytes [8]byte
			if _, err := rand.Read(bytes[:]); err == nil {
				u.query = strconv.FormatUint(binary.LittleEndian.Uint64(bytes[:]), 10)
			}
		default:
			if key == 8 || key == 127 || key >= '0' && key <= '9' {
				u.query = editText(u.query, key, 20)
			}
		}
		return true
	case panelEmpty:
		if key == '\r' || key == '\n' || key == '-' {
			u.panel = panelNone
			return a.atlasNavigateBack()
		}
	}
	return false
}

func editText(text string, key rune, limit int) string {
	if key == 8 || key == 127 {
		_, size := utf8.DecodeLastRuneInString(text)
		return text[:len(text)-size]
	}
	if unicode.IsPrint(key) && len(text) < limit {
		return text + string(key)
	}
	return text
}

func (a *app) setSeed(seed uint64) {
	m := a.atlas
	m.options.Seed = seed
	m.frame, m.pathDirty, m.ui.panel = nil, true, panelNone
	if save := m.options.SaveSeed; save != nil {
		if err := save(seed); err != nil {
			a.message = "Seed changed for this session: " + err.Error()
		}
	}
}
