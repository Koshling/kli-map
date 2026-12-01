package frontend

import (
	"math"
	"sort"
)

const (
	mapWidth  = 256
	mapHeight = 128
	mapCells  = mapWidth * mapHeight
)

type site struct {
	seed   uint64
	center int
	quota  int
}

type point struct{ x, y float64 }

func mix(seed uint64) uint64 {
	seed = (seed ^ seed>>30) * 0xbf58476d1ce4e5b9
	seed = (seed ^ seed>>27) * 0x94d049bb133111eb
	return seed ^ seed>>31
}

func unit(seed uint64) float64 { return float64(mix(seed)>>11) / (1 << 53) }

func noise(seed uint64, x, y float64) float64 {
	i, j := int(x), int(y)
	u, v := x-float64(i), y-float64(j)
	u, v = u*u*(3-2*u), v*v*(3-2*v)
	at := func(x, y int) float64 { return unit(seed ^ mix(uint64(x+1)) ^ mix(uint64(y+1)*131)) }
	a, b := at(i, j), at(i, j+1)
	return (a+u*(at(i+1, j)-a))*(1-v) + (b+u*(at(i+1, j+1)-b))*v - .5
}

func warped(seed uint64) []point {
	points := make([]point, mapCells)
	for i := range points {
		x, y := float64(i%mapWidth), float64(i/mapWidth)
		points[i] = point{
			x + 42*noise(seed, x/39, y/39) + 10*noise(seed+1, x/12, y/12),
			y + 42*noise(seed+2, x/39, y/39) + 10*noise(seed+3, x/12, y/12),
		}
	}
	return points
}

func distance(a, b point) float64 {
	dx, dy := a.x-b.x, a.y-b.y
	return dx*dx + dy*dy
}

func neighbors(p int) [4]int {
	n := [4]int{-1, -1, -1, -1}
	if p%mapWidth > 0 {
		n[0] = p - 1
	}
	if p%mapWidth < mapWidth-1 {
		n[1] = p + 1
	}
	if p >= mapWidth {
		n[2] = p - mapWidth
	}
	if p < mapCells-mapWidth {
		n[3] = p + mapWidth
	}
	return n
}

func quotas(weights []float64, budget int) []int {
	q := make([]int, len(weights))
	order := make([]int, len(weights))
	remainder := make([]float64, len(weights))
	var total float64
	for _, weight := range weights {
		total += weight
	}
	if total == 0 {
		return q
	}
	left := budget
	for i, weight := range weights {
		exact := float64(budget) * (weight / total)
		q[i] = int(exact)
		remainder[i], order[i] = exact-float64(q[i]), i
		left -= q[i]
	}
	sort.SliceStable(order, func(i, j int) bool { return remainder[order[i]] > remainder[order[j]] })
	for i := 0; i < left; i++ {
		q[order[i]]++
	}
	return q
}

// chooseCenters samples the parent mask from each object's seed. Size is
// deliberately absent from the score. The earlier IDs keep their first choice.
func chooseCenters(sites []site, cells []int, world bool) {
	used := make([]bool, mapCells)
	allowed := make([]bool, mapCells)
	for _, p := range cells {
		allowed[p] = true
	}
	centers := make([]int, 0, len(sites))
	for i := range sites {
		s := &sites[i]
		s.center = -1
		if s.quota == 0 {
			continue
		}
		best := -1.0
		for sample := range 128 {
			p := int(mix(s.seed+uint64(sample)) % mapCells)
			if used[p] || !allowed[p] {
				continue
			}
			score := float64(mapWidth * mapWidth)
			x, y := p%mapWidth, p/mapWidth
			if world {
				edge := float64(min(x, mapWidth-1-x, y, mapHeight-1-y))
				score = 5 * edge * edge
			}
			for _, center := range centers {
				dx, dy := x-center%mapWidth, y-center/mapWidth
				score = min(score, float64(dx*dx+dy*dy))
			}
			if score > best {
				best, s.center = score, p
			}
		}
		if s.center < 0 {
			x, y := int(s.seed%mapWidth), int(s.seed>>32%mapHeight)
			best := mapWidth*mapWidth + mapHeight*mapHeight
			for _, p := range cells {
				dx, dy := p%mapWidth-x, p/mapWidth-y
				if d := dx*dx + dy*dy; d < best && !used[p] {
					best = d
					s.center = p
				}
			}
		}
		if s.center >= 0 {
			used[s.center] = true
			centers = append(centers, s.center)
		}
	}
}

type claim struct {
	cell, owner int
	cost        float64
}

type frontier []claim

func (f frontier) less(i, j int) bool {
	a, b := f[i], f[j]
	if a.cost != b.cost {
		return a.cost < b.cost
	}
	if a.owner != b.owner {
		return a.owner < b.owner
	}
	return a.cell < b.cell
}
func (f *frontier) push(c claim) {
	*f = append(*f, c)
	q := *f
	for i := len(q) - 1; i > 0; {
		parent := (i - 1) / 2
		if !q.less(i, parent) {
			break
		}
		q[i], q[parent] = q[parent], q[i]
		i = parent
	}
}

func (f *frontier) pop() claim {
	q := *f
	first := q[0]
	q[0] = q[len(q)-1]
	q = q[:len(q)-1]
	for i := 0; 2*i+1 < len(q); {
		child := 2*i + 1
		if child+1 < len(q) && q.less(child+1, child) {
			child++
		}
		if !q.less(child, i) {
			break
		}
		q[i], q[child] = q[child], q[i]
		i = child
	}
	*f = q
	return first
}

// grow uses -2 outside the mask and -1 for claimable land or open water.
func grow(sites []site, cells []int, field []point, coast bool) []int {
	owners := ownership(cells)
	counts := make([]int, len(sites))
	var queue frontier
	push := func(p, owner int, cost float64) {
		s := sites[owner]
		for _, n := range neighbors(p) {
			if n >= 0 && owners[n] == -1 {
				next := distance(field[n], field[s.center]) / float64(s.quota)
				queue.push(claim{n, owner, max(cost+.0001, next)})
			}
		}
	}
	for id, s := range sites {
		if s.center >= 0 {
			owners[s.center], counts[id] = id, 1
		}
	}
	for id, s := range sites {
		if s.center >= 0 {
			push(s.center, id, 0)
		}
	}
	for len(queue) != 0 {
		c := queue.pop()
		if owners[c.cell] != -1 || counts[c.owner] >= sites[c.owner].quota {
			continue
		}
		if coast && touchesOther(owners, c.cell, c.owner) {
			continue
		}
		owners[c.cell] = c.owner
		counts[c.owner]++
		push(c.cell, c.owner, c.cost)
	}
	if coast {
		return owners
	}
	// Fill any gaps left by blocked fronts. A disconnected piece of the
	// parent may contain no center, so seed that piece from its closest site.
	for _, p := range cells {
		if owners[p] >= 0 {
			push(p, owners[p], 0)
		}
	}
	for _, p := range cells {
		for len(queue) != 0 {
			c := queue.pop()
			if owners[c.cell] == -1 {
				owners[c.cell] = c.owner
				push(c.cell, c.owner, c.cost)
			}
		}
		if owners[p] == -1 {
			owner := nearest(p, sites, field, nil)
			if owner >= 0 {
				owners[p] = owner
				push(p, owner, 0)
			}
		}
	}
	return owners
}

func touchesOther(owners []int, p, owner int) bool {
	for _, n := range neighbors(p) {
		if n >= 0 && owners[n] >= 0 && owners[n] != owner {
			return true
		}
	}
	return false
}

func ownership(cells []int) []int {
	owners := make([]int, mapCells)
	for i := range owners {
		owners[i] = -2
	}
	for _, p := range cells {
		owners[p] = -1
	}
	return owners
}

func nearest(p int, sites []site, field []point, bias []float64) int {
	best, cost := -1, math.Inf(1)
	for i, s := range sites {
		if s.center < 0 {
			continue
		}
		d := distance(field[p], field[s.center])
		if bias != nil {
			d -= bias[i]
		}
		if d < cost {
			best, cost = i, d
		}
	}
	return best
}

func powerDiagram(sites []site, cells []int, field []point) []int {
	owners := ownership(cells)
	bias := make([]float64, len(sites))
	counts := make([]int, len(sites))
	pinned := ownership(cells)
	for i, s := range sites {
		if s.center >= 0 {
			pinned[s.center] = i
		}
	}
	for range 28 {
		clear(counts)
		for _, p := range cells {
			i := pinned[p]
			if i < 0 {
				i = nearest(p, sites, field, bias)
			}
			owners[p] = i
			if i >= 0 {
				counts[i]++
			}
		}
		for i, s := range sites {
			bias[i] += .65 * float64(s.quota-counts[i])
		}
	}
	return owners
}

// adjust exchanges border cells while protecting sites and preferring cells
// embedded in the receiving territory. It stops after a bounded number of passes.
func adjust(owners, cells []int, sites []site) {
	counts := make([]int, len(sites))
	for _, p := range cells {
		if i := owners[p]; i >= 0 {
			counts[i]++
		}
	}
	for pass := range 12 {
		changed := false
		for i := range cells {
			if pass%2 == 1 {
				i = len(cells) - 1 - i
			}
			p := cells[i]
			from := owners[p]
			if from < 0 || sites[from].center == p || counts[from] <= sites[from].quota {
				continue
			}
			ns := neighbors(p)
			// Avoid shaving a one-cell bridge through the donor territory.
			horizontal := ns[0] >= 0 && ns[1] >= 0 && owners[ns[0]] == from && owners[ns[1]] == from
			vertical := ns[2] >= 0 && ns[3] >= 0 && owners[ns[2]] == from && owners[ns[3]] == from
			if horizontal || vertical {
				continue
			}
			best, score := -1, 0
			for _, n := range ns {
				if n < 0 {
					continue
				}
				to := owners[n]
				if to < 0 || to == from || counts[to] >= sites[to].quota {
					continue
				}
				adjacent := 0
				for _, neighbor := range ns {
					if neighbor >= 0 && owners[neighbor] == to {
						adjacent++
					}
				}
				if adjacent > score {
					best, score = to, adjacent
				}
			}
			if best >= 0 && (score >= 2 || pass >= 8) {
				owners[p] = best
				counts[from]--
				counts[best]++
				changed = true
			}
		}
		if !changed && pass >= 8 {
			break
		}
	}
}
