package frontend

import (
	"hash/fnv"
	"math"
	"math/bits"
	"slices"
	"sort"
	"time"

	"kli-map/internal/backend"
	"kli-map/internal/render"
)

type Options struct {
	Refresh        time.Duration
	Demo, FileDemo bool
	Seed           uint64
	Style          render.MapStyle
	Voronoi        bool
	Light          bool
	NoAnimation    bool
	NoColor        bool
	NoCache        bool
	SaveSeed       func(uint64) error
}

type landKind uint8

const (
	political landKind = iota
	freeLand
	unknownLand
	unattributed
	grouped
)

type land struct {
	id     backend.ID
	kind   landKind
	weight float64
	color  uint8
	target int
	actual int
	center int
	mark   int
	file   bool
}

type mapShape [mapCells / 64]uint64

func (s *mapShape) add(p int) { s[p/64] |= 1 << (p % 64) }
func (s mapShape) cells() []int {
	size := 0
	for _, word := range s {
		size += bits.OnesCount64(word)
	}
	cells := make([]int, 0, size)
	for i, word := range s {
		for word != 0 {
			cells = append(cells, 64*i+bits.TrailingZeros64(word))
			word &= word - 1
		}
	}
	return cells
}

type atlasFrame struct {
	land    []land
	surface []int
	groups  map[backend.ID]mapShape
	marks   map[int]uint8
	markIDs map[int]backend.ID
	fit     render.MapBounds
}

type atlasState struct {
	options   Options
	used      bool
	frame     *atlasFrame
	path      []mapShape
	snapshots map[backend.ID]backend.Snapshot
	recent    []backend.ID
	rootQueue []backend.Volume
	progress  *backend.Snapshot
	pathDirty bool
	ui        atlasUI
}

func newAtlas(options Options) *atlasState {
	return &atlasState{options: options, snapshots: make(map[backend.ID]backend.Snapshot)}
}

func (m *atlasState) refresh(volumes []backend.Volume, invalid map[string]bool) {
	// Retain the last surveyed continents while R replaces their snapshots.
	roots := make(map[backend.ID]backend.Snapshot, len(volumes))
	for _, v := range volumes {
		if old, ok := m.snapshots[v.Root()]; ok && !invalid[v.ID] {
			roots[v.Root()] = old
		}
	}
	m.snapshots, m.recent, m.frame = roots, nil, nil
	m.pathDirty = true
	m.rootQueue = slices.Clone(volumes)
}

func (m *atlasState) rootIndex(id backend.ID) int {
	return slices.IndexFunc(m.rootQueue, func(v backend.Volume) bool { return v.Root() == id })
}

func (m *atlasState) rootWaiting(id backend.ID) bool { return m.rootIndex(id) >= 0 }

func (m *atlasState) finishRoot(id backend.ID) {
	if i := m.rootIndex(id); i >= 0 {
		m.rootQueue = slices.Delete(m.rootQueue, i, i+1)
	}
}

func (m *atlasState) save(view backend.Snapshot) {
	id := view.Current.ID
	m.snapshots[id] = view
	if id.Path != "" {
		for i, old := range m.recent {
			if old == id {
				m.recent = append(m.recent[:i], m.recent[i+1:]...)
				break
			}
		}
		m.recent = append(m.recent, id)
		entries := 0
		for _, recent := range m.recent {
			entries += snapshotEntries(m.snapshots[recent])
		}
		// Keep the newest snapshot even for a directory with many entries.
		// Older snapshots can be surveyed again on explicit navigation.
		for len(m.recent) > 12 || len(m.recent) > 1 && entries > 65536 {
			entries -= snapshotEntries(m.snapshots[m.recent[0]])
			delete(m.snapshots, m.recent[0])
			m.recent = m.recent[1:]
		}
	}
	m.frame = nil
}

func snapshotEntries(view backend.Snapshot) int {
	count := len(view.Children)
	for _, preview := range view.Previews {
		count += len(preview.Children)
	}
	return count
}

func territorySeed(seed uint64, id backend.ID, kind landKind) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id.Volume))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(id.Path))
	return mix(seed ^ h.Sum64() ^ mix(uint64(kind)))
}

func idLess(a, b backend.ID) bool {
	if a.Volume != b.Volume {
		return a.Volume < b.Volume
	}
	return a.Path < b.Path
}

func unknownState(state backend.State) bool {
	return state != backend.Complete && state != backend.Excluded
}

// Volume partitions distinguish reported physical space from byte contributions
// measured by Scan. An oversubscribed slice is scaled into occupied land only.
func territoryWeights(view backend.Snapshot, v backend.Volume, root, used bool) []land {
	var children []land
	omitted := view.Current.Bytes
	retainedUnavailable := 0
	var measured float64
	unknown := 0
	childrenInView := view.Children
	if view.Limited && len(view.Previews) != 0 {
		// Directory summaries are ranked independently. A large file can
		// displace a directory from Children without displacing its survey.
		seen := make(map[backend.ID]bool, len(view.Children))
		for _, child := range view.Children {
			seen[child.ID] = true
		}
		for _, preview := range view.Previews {
			if !seen[preview.Current.ID] {
				if len(childrenInView) == len(view.Children) {
					childrenInView = slices.Clone(view.Children)
				}
				childrenInView = append(childrenInView, preview.Current)
			}
		}
	}
	for _, child := range childrenInView {
		kind := political
		if child.State == backend.Unavailable || child.Bytes == 0 && unknownState(child.State) {
			kind = unknownLand
			unknown++
		}
		if child.State == backend.Unavailable {
			retainedUnavailable++
		}
		weight := float64(child.Bytes)
		if child.State == backend.Excluded {
			weight = 0
		} else {
			omitted -= min(omitted, child.Bytes)
		}
		measured += weight
		children = append(children, land{id: child.ID, kind: kind, weight: weight, file: child.Kind == backend.File})
	}
	if view.Limited && omitted > 0 {
		children = append(children, land{id: view.Current.ID, kind: grouped, weight: float64(omitted)})
		measured += float64(omitted)
	}
	if view.UnavailableChildren > retainedUnavailable || unknown == 0 && viewSeen(view) && unknownState(view.Current.State) {
		children = append(children, land{id: view.Current.ID, kind: unknownLand})
		unknown++
	}
	base := measured
	occupied, reliable := v.Space.Used()
	if root && reliable {
		base = float64(occupied)
	}
	if unknown > 0 {
		reserve := .025 * max(1, base) / float64(unknown)
		for i := range children {
			if children[i].kind == unknownLand && children[i].weight == 0 {
				children[i].weight = reserve
			}
		}
	}
	var attributed float64
	for _, child := range children {
		attributed += child.weight
	}
	background := unattributed
	if unknownState(view.Current.State) {
		background = unknownLand
	}
	if root && reliable {
		if !viewSeen(view) {
			children = append(children, land{id: view.Current.ID, kind: unknownLand, weight: base})
		} else {
			// Reserve for unknown entries comes out of occupied space. Any
			// residual physical space has no proven attribution or cause.
			if attributed > base {
				for i := range children {
					children[i].weight *= base / attributed
				}
			} else if attributed < base {
				children = append(children, land{id: view.Current.ID, kind: unattributed, weight: base - attributed})
			}
		}
		if !used && v.Space.Free > 0 {
			children = append(children, land{id: view.Current.ID, kind: freeLand, weight: float64(v.Space.Free)})
		}
	} else if attributed == 0 {
		children = append(children, land{id: view.Current.ID, kind: background, weight: 1})
	}
	if root && reliable && occupied == 0 && (used || v.Space.Total == 0) {
		children = append(children, land{id: view.Current.ID, kind: unattributed, weight: 1})
	}
	return children
}

func viewSeen(view backend.Snapshot) bool {
	return view.Current.State != backend.Unexplored && !(view.Current.State == backend.Scanning && len(view.Children) == 0) &&
		view.Current.State != backend.Unavailable && !(view.Current.State == backend.Canceled && len(view.Children) == 0)
}

const maxSites = 48

// Keep the largest contributors as areas and share one area among the
// remaining measured contributors. Small or empty entries may have a mark.
func limitSites(regions []land, parent backend.ID) ([]land, []land) {
	sort.Slice(regions, func(i, j int) bool {
		if regions[i].weight != regions[j].weight {
			return regions[i].weight > regions[j].weight
		}
		if regions[i].kind != regions[j].kind {
			return regions[i].kind < regions[j].kind
		}
		return idLess(regions[i].id, regions[j].id)
	})
	kept := make([]land, 0, min(len(regions), maxSites))
	var marked []land
	rest := [2]land{{id: parent, kind: grouped}, {id: parent, kind: unknownLand}}
	for _, r := range regions {
		if r.id == parent {
			switch r.kind {
			case grouped:
				rest[0].weight += r.weight
				continue
			case unknownLand:
				rest[1].weight += r.weight
				continue
			}
		}
		if r.weight > 0 && (r.id == parent || len(kept) < maxSites-5) {
			kept = append(kept, r)
		} else {
			if len(marked) < 64 {
				marked = append(marked, r)
			}
			i := 0
			if r.kind == unknownLand {
				i = 1
			}
			rest[i].weight += r.weight
		}
	}
	for _, r := range rest {
		if r.weight > 0 {
			kept = append(kept, r)
		}
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if kept[i].id == kept[j].id {
			return kept[i].kind < kept[j].kind
		}
		return idLess(kept[i].id, kept[j].id)
	})
	return kept, marked
}

func sitesFor(regions []land, budget int, seed uint64) []site {
	weights := make([]float64, len(regions))
	for i, r := range regions {
		weights[i] = r.weight
	}
	areas := quotas(weights, budget)
	sites := make([]site, len(regions))
	for i, r := range regions {
		sites[i] = site{seed: territorySeed(seed, r.id, r.kind), quota: areas[i]}
	}
	return sites
}

type atlasBuilder struct {
	*atlasFrame
	*atlasState
	field []point
}

func (m *atlasState) build(volumes []backend.Volume, target backend.ID, view backend.Snapshot) *atlasFrame {
	f := &atlasFrame{surface: make([]int, mapCells), marks: make(map[int]uint8), groups: make(map[backend.ID]mapShape)}
	b := atlasBuilder{atlasFrame: f, atlasState: m, field: warped(m.options.Seed)}
	if target.Volume == "" {
		b.world(volumes)
	} else {
		shape := baseShape()
		if len(m.path) > 0 {
			shape = m.path[len(m.path)-1]
		}
		for _, v := range volumes {
			if v.ID == target.Volume {
				cells := shape.cells()
				b.politicalField(cells, v)
				b.partition(cells, view, v, true, true)
				break
			}
		}
	}
	for p, i := range f.surface {
		if i != 0 {
			f.fit.Include(p%mapWidth, p/mapWidth)
		}
	}
	for p := range f.marks {
		f.fit.Include(p%mapWidth, p/mapWidth)
	}
	return f
}

func (b *atlasBuilder) world(volumes []backend.Volume) {
	volumes = append([]backend.Volume(nil), volumes...)
	sort.Slice(volumes, func(i, j int) bool { return volumes[i].ID < volumes[j].ID })
	var regions []land
	for _, v := range volumes {
		space, known := v.Space.Total, v.Space.Known && !v.Space.TotalMayReflectQuota
		if b.used {
			space, known = v.Space.Used()
		}
		if !known {
			space = 0
		}
		regions = append(regions, land{id: v.Root(), weight: float64(space)})
	}
	// An unknown capacity gets a locator, just as a volume below one cell does.
	cells := baseShape().cells()
	landPercent := 33 + int(mix(b.options.Seed)%7)
	sites := sitesFor(regions, mapCells*landPercent/100, b.options.Seed)
	chooseCenters(sites, cells, true)
	coast := grow(sites, cells, b.field, true)
	parts := make([][]int, len(sites))
	var water []int
	for _, p := range cells {
		if i := coast[p]; i >= 0 {
			parts[i] = append(parts[i], p)
		} else if !touchesOther(coast, p, -1) {
			water = append(water, p)
		}
	}
	for i, v := range volumes {
		r := regions[i]
		r.target, r.actual, r.center, r.mark = sites[i].quota, len(parts[i]), sites[i].center, -1
		if len(parts[i]) == 0 {
			color := uint8(1)
			if !v.Space.Known || v.Space.TotalMayReflectQuota {
				color = 8
			}
			r.mark = b.addMark(water, r, color)
		}
		b.land = append(b.land, r)
		if len(parts[i]) != 0 {
			b.remember(v.Root(), parts[i])
		}
		view, found := b.snapshots[v.Root()]
		if !found {
			view.Current.ID = v.Root()
		}
		b.politicalField(parts[i], v)
		b.partition(parts[i], view, v, true, false)
	}
}

// The coast uses the full warp. Each continent then blends its disjoint
// cells toward straight coordinates once, including all nested provinces.
func (b *atlasBuilder) politicalField(cells []int, v backend.Volume) {
	strength := .14 + .55*unit(territorySeed(b.options.Seed, v.Root(), political))
	for _, p := range cells {
		x, y := float64(p%mapWidth), float64(p/mapWidth)
		b.field[p] = point{x + strength*(b.field[p].x-x), y + strength*(b.field[p].y-y)}
	}
}

func (b *atlasBuilder) partition(cells []int, view backend.Snapshot, v backend.Volume, groups, preview bool) {
	if len(cells) == 0 {
		return
	}
	parent := view.Current.ID
	regions, marked := limitSites(territoryWeights(view, v, parent.Path == "", b.used), parent)
	seed := territorySeed(b.options.Seed, parent, political)
	sites := sitesFor(regions, len(cells), seed)
	chooseCenters(sites, cells, false)
	var owners []int
	if len(sites) == 1 {
		owners = ownership(cells)
		for _, p := range cells {
			owners[p] = 0
		}
	} else if b.options.Voronoi {
		owners = powerDiagram(sites, cells, b.field)
	} else {
		owners = grow(sites, cells, b.field, false)
	}
	adjust(owners, cells, sites)
	colorRegions(regions, owners, cells, seed)
	parts := make([][]int, len(regions))
	base := len(b.land) + 1
	for _, p := range cells {
		if i := owners[p]; i >= 0 {
			parts[i] = append(parts[i], p)
			b.surface[p] = base + i
		}
	}
	for i, r := range regions {
		r.target, r.actual, r.center, r.mark = sites[i].quota, len(parts[i]), sites[i].center, -1
		if r.actual < 5 && r.id != parent {
			r.mark = b.addMark(cells, r, r.color)
		}
		b.land = append(b.land, r)
		if groups && r.id != parent && len(parts[i]) > 0 {
			b.remember(r.id, parts[i])
		}
	}
	for _, r := range marked {
		r.center = -1
		color := uint8(9)
		if r.kind == unknownLand {
			color = 8
		} else if r.weight > 0 {
			color = 1
		}
		r.mark = b.addMark(cells, r, color)
		b.land = append(b.land, r)
	}
	if preview {
		for i, r := range regions {
			if r.id == parent || len(parts[i]) < 64 {
				continue
			}
			if child, ok := b.snapshot(r.id); ok {
				interior := make([]int, 0, len(parts[i]))
				for _, p := range parts[i] {
					inside := true
					for _, n := range neighbors(p) {
						if n < 0 || owners[n] != i {
							inside = false
							break
						}
					}
					if inside {
						interior = append(interior, p)
					}
				}
				if len(interior) >= 16 {
					b.partition(interior, child, v, true, false)
				}
			}
		}
	}
}

func colorRegions(regions []land, owners, cells []int, seed uint64) {
	adjacent := make([]uint64, len(regions))
	for _, p := range cells {
		i := owners[p]
		if i < 0 {
			continue
		}
		for _, n := range neighbors(p) {
			if n >= 0 && owners[n] >= 0 && owners[n] != i {
				adjacent[i] |= 1 << owners[n]
			}
		}
	}
	colors := [...]uint8{2, 3, 4, 5, 6, 7}
	for i := range regions {
		r := &regions[i]
		switch r.kind {
		case freeLand:
			r.color = 1
		case unknownLand:
			r.color = 8
		case unattributed:
			r.color = 9
		case grouped:
			r.color = 11
		default:
			var forbidden uint16
			for j, other := range regions[:i] {
				if adjacent[i]&(1<<j) != 0 {
					forbidden |= 1 << other.color
				}
			}
			start := int(territorySeed(seed, r.id, r.kind) % 4)
			r.color = colors[start]
			for j := range colors {
				c := colors[j]
				if j < 4 {
					c = colors[(j+start)%4]
				}
				if forbidden&(1<<c) == 0 {
					r.color = c
					break
				}
			}
		}
	}
}

func (b *atlasBuilder) remember(id backend.ID, cells []int) {
	var shape mapShape
	for _, p := range cells {
		shape.add(p)
	}
	b.groups[id] = shape
}

func (b *atlasBuilder) addMark(cells []int, r land, color uint8) int {
	if len(cells) == 0 {
		return -1
	}
	// Probe absolute coordinates. Changes to weights, territory state or
	// other markers leave this ID's locator alone while the cell is eligible.
	seed := territorySeed(b.options.Seed, r.id, political)
	if b.markIDs == nil {
		b.markIDs = make(map[int]backend.ID)
	}
	place := func(p int) bool {
		if id, taken := b.markIDs[p]; taken && id != r.id {
			return false
		}
		b.markIDs[p], b.marks[p] = r.id, color
		return true
	}
	for i := range 128 {
		p := int(mix(seed+uint64(i)) % mapCells)
		if _, ok := slices.BinarySearch(cells, p); ok && place(p) {
			return p
		}
	}
	start := int(seed % uint64(len(cells)))
	for i := range len(cells) {
		p := cells[(start+i)%len(cells)]
		if place(p) {
			return p
		}
	}
	return -1
}

func baseShape() mapShape {
	var shape mapShape
	for y := 8; y < mapHeight-8; y++ {
		for x := 10; x < mapWidth-10; x++ {
			shape.add(y*mapWidth + x)
		}
	}
	return shape
}

func enlarged(shape mapShape) mapShape {
	var bounds render.MapBounds
	for _, p := range shape.cells() {
		bounds.Include(p%mapWidth, p/mapWidth)
	}
	if bounds.Width() < 5 || bounds.Height() < 5 {
		// A locator has no silhouette worth enlarging.
		return baseShape()
	}
	var out mapShape
	scale := min(.88*mapWidth/float64(bounds.Width()), .84*mapHeight/float64(bounds.Height()))
	for p := range mapCells {
		x := int(math.Floor((float64(p%mapWidth)+.5-mapWidth/2)/scale + float64(bounds.MinX+bounds.MaxX)/2))
		y := int(math.Floor((float64(p/mapWidth)+.5-mapHeight/2)/scale + float64(bounds.MinY+bounds.MaxY)/2))
		if x >= 0 && x < mapWidth && y >= 0 && y < mapHeight {
			old := y*mapWidth + x
			if shape[old/64]&(1<<(old%64)) != 0 {
				out.add(p)
			}
		}
	}
	return out
}
