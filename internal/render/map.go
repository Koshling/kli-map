package render

import (
	"fmt"
	"slices"
	"strings"
)

type MapStyle string

const (
	HalfBlock MapStyle = "half-block"
	ASCII     MapStyle = "ascii"
	Braille   MapStyle = "braille"
)

type MapBounds struct {
	MinX, MinY, MaxX, MaxY int
	valid                  bool
}

func (b *MapBounds) Include(x, y int) {
	if !b.valid {
		*b = MapBounds{x, y, x + 1, y + 1, true}
		return
	}
	b.MinX, b.MinY = min(b.MinX, x), min(b.MinY, y)
	b.MaxX, b.MaxY = max(b.MaxX, x+1), max(b.MaxY, y+1)
}

func (b MapBounds) Width() int  { return b.MaxX - b.MinX }
func (b MapBounds) Height() int { return b.MaxY - b.MinY }

// MapMark is a grid coordinate projected independently of cell sampling.
type MapMark struct {
	X, Y  int
	Color uint8
	Owner int
}

type Map struct {
	Monochrome bool
	Bounds     MapBounds
	Sample     func(x, y int) uint8
	Region     func(x, y int) int
	Owner      func(x, y int) int
	Marks      []MapMark
	Labels     []MapLabel
}

type MapLabel struct {
	Owner, X, Y int
	Text        string
}

type labelPlacement struct {
	text  string
	width int
	owner int
}

// Projection is shared by drawing, annotations, and pointer input.
type Projection struct {
	world             Map
	Width, Height     int
	style             MapStyle
	scale, midX, midY float64
	markers           map[int][]MapMark
	labels            map[int]labelPlacement
	covered           map[int]int
	Numbers           map[int]string
	labelRows         map[int]int
	baseRows          []string
	baseLight         bool
}

type pen struct{ foreground, background uint8 }

var ink = [...]string{"39", "97", "36", "32", "33", "35", "31", "34", "91", "90", "96", "37"}
var paper = [...]string{"49", "107", "46", "42", "43", "45", "41", "44", "101", "100", "106", "47"}
var shades = [...]rune{' ', '.', ':', '/', '=', '\\', 'x', '~', '?', ',', '*', ';'}
var brailleShades = [...]rune{0, 0x09, 0x95, 0xaa, 0x5a, 0xa5, 0x69, 0x96, 0xdb, 0x12, 0xff, 0x33}

func (m Map) Rows(width, height int, style MapStyle) []string {
	return m.Project(width, height, style, 0).Rows(-1, -1, 0, false)
}

func (m Map) Project(width, height int, style MapStyle, selected int) *Projection {
	p := &Projection{world: m, Width: width, Height: height, style: style}
	if !m.Bounds.valid || width <= 0 || height <= 0 {
		return p
	}
	// A typical monospace glyph is twice as tall as it is wide. Every style
	// uses the very same viewport in world units.
	p.scale = min(float64(max(1, width-6))/float64(m.Bounds.Width()), float64(max(1, height-2)*2)/float64(m.Bounds.Height()))
	p.midX = float64(m.Bounds.MinX+m.Bounds.MaxX) / 2
	p.midY = float64(m.Bounds.MinY+m.Bounds.MaxY) / 2
	p.markers = make(map[int][]MapMark, len(m.Marks))
	for _, mark := range m.Marks {
		x, y := p.Point(mark.X, mark.Y)
		if p.contains(x, y) {
			at := y*width + x
			p.markers[at] = append(p.markers[at], mark)
		}
	}
	p.placeLabels(selected)
	return p
}

func (p *Projection) Point(x, y int) (int, int) {
	return intFloor((float64(x)+.5-p.midX)*p.scale + float64(p.Width)/2),
		intFloor((float64(y)+.5-p.midY)*p.scale/2 + float64(p.Height)/2)
}

func (p *Projection) contains(x, y int) bool {
	return p.scale > 0 && x >= 0 && x < p.Width && y >= 0 && y < p.Height
}

func (p *Projection) samples(x, y int) ([8][2]int, int) {
	var coords [8][2]int
	columns, rows := 1, 2
	switch p.style {
	case ASCII:
		rows = 1
	case Braille:
		columns, rows = 2, 4
	}
	for i := range columns * rows {
		dx := float64(x) + (float64(i/rows)+.5)/float64(columns)
		dy := float64(y) + (float64(i%rows)+.5)/float64(rows)
		coords[i] = [2]int{intFloor(p.midX + (dx-float64(p.Width)/2)/p.scale),
			intFloor(p.midY + (dy-float64(p.Height)/2)*2/p.scale)}
	}
	return coords, columns * rows
}

// Hits returns the visible marker first, then owners in sample order.
// The caller can cycle through the result on repeated clicks.
func (p *Projection) Hits(x, y int, dst []int) []int {
	if !p.contains(x, y) || p.world.Owner == nil {
		return dst
	}
	at := y*p.Width + x
	if owner := p.covered[at]; owner != 0 {
		return append(dst, owner)
	}
	push := func(owner int) {
		if owner == 0 {
			return
		}
		for _, seen := range dst {
			if seen == owner {
				return
			}
		}
		dst = append(dst, owner)
	}
	for _, mark := range p.markers[at] {
		push(mark.Owner)
	}
	coords, count := p.samples(x, y)
	for _, coord := range coords[:count] {
		push(p.world.Owner(coord[0], coord[1]))
	}
	return dst
}

func (p *Projection) First(owner int) (int, int, bool) {
	for y := range p.Height {
		for x := range p.Width {
			var buffer [16]int
			for _, candidate := range p.Hits(x, y, buffer[:0]) {
				if candidate == owner {
					return x, y, true
				}
			}
		}
	}
	return 0, 0, false
}

func (p *Projection) placeLabels(selected int) {
	if p.world.Owner == nil || len(p.world.Labels) == 0 {
		return
	}
	p.labels = make(map[int]labelPlacement)
	p.covered = make(map[int]int)
	p.Numbers = make(map[int]string)
	p.labelRows = make(map[int]int)
	number := 0
	for _, priority := range []bool{true, false} {
		for _, label := range p.world.Labels {
			if (label.Owner == selected) != priority {
				continue
			}
			cx, cy := p.Point(label.X, label.Y)
			for _, limit := range []int{22, 10, 5, 0} {
				text, width := FitWidth(label.Text, limit)
				if limit == 0 {
					text = fmt.Sprint(number + 1)
					width = len(text)
				}
				if width == 0 || !p.placeLabel(label.Owner, cx, cy, text, width) {
					continue
				}
				if limit == 0 {
					number++
					p.Numbers[label.Owner] = text
				}
				break
			}
		}
	}
}

func (p *Projection) placeLabel(owner, cx, cy int, text string, width int) bool {
	for dy := range 11 {
		y := cy + (dy+1)/2*(1-2*(dy%2))
		for dx := range 19 {
			x := cx - width/2 + (dx+1)/2*(1-2*(dx%2))
			if !p.contains(x, y) || !p.contains(x+width-1, y) {
				continue
			}
			fits := true
			for col := x; col < x+width; col++ {
				at := y*p.Width + col
				coords, count := p.samples(col, y)
				if p.covered[at] != 0 || len(p.markers[at]) != 0 {
					fits = false
					break
				}
				for _, c := range coords[:count] {
					if p.world.Owner(c[0], c[1]) != owner {
						fits = false
						break
					}
				}
				if !fits {
					break
				}
			}
			if fits {
				at := y*p.Width + x
				p.labels[at] = labelPlacement{text, width, owner}
				p.labelRows[owner] = y
				for col := range width {
					p.covered[at+col] = owner
				}
				return true
			}
		}
	}
	return false
}

func (p *Projection) Rows(cursorX, cursorY, selected int, light bool) []string {
	if p.Width <= 0 || p.Height <= 0 {
		return nil
	}
	if p.scale == 0 {
		return make([]string, p.Height)
	}
	if p.baseRows == nil || p.baseLight != light {
		p.baseRows = make([]string, p.Height)
		p.baseLight = light
		for y := range p.baseRows {
			p.baseRows[y] = p.row(y, -1, 0, light)
		}
	}
	rows := slices.Clone(p.baseRows)
	hasCursor := p.contains(cursorX, cursorY)
	if hasCursor {
		rows[cursorY] = p.row(cursorY, cursorX, selected, light)
	}
	if y, ok := p.labelRows[selected]; ok && (!hasCursor || cursorY != y) {
		rows[y] = p.row(y, -1, selected, light)
	}
	return rows
}

func (p *Projection) row(y, cursorX, selected int, light bool) string {
	var row strings.Builder
	row.Grow(p.Width)
	var current pen
	for x := 0; x < p.Width; x++ {
		var glyph rune
		var stylePen pen
		at := y*p.Width + x
		label, hasLabel := p.labels[at]
		marks := p.markers[at]
		if hasLabel {
			code := "30;107"
			if label.owner == selected {
				code = "1;30;106"
			}
			if p.world.Monochrome {
				row.WriteString(label.text)
			} else {
				row.WriteString(Styled(code, label.text))
			}
			current = pen{}
			x += label.width - 1
			continue
		}
		if x == cursorX && p.covered[at] == 0 {
			glyph, stylePen = '+', pen{10, 0}
		} else if len(marks) > 0 {
			mark := marks[0]
			glyph, stylePen = '*', pen{mark.Color, 0}
			if len(marks) > 1 {
				glyph = '#'
			}
		} else {
			coords, count := p.samples(x, y)
			var colors [8]uint8
			for i, c := range coords[:count] {
				colors[i] = p.world.Sample(c[0], c[1])
			}
			switch p.style {
			case ASCII:
				color := colors[0]
				glyph, stylePen = shades[color], pen{color, 0}
				if color >= 2 && color <= 7 {
					if edge := p.landEdge(coords[0], false); edge != 0 {
						glyph = edge
					}
				}
			case Braille:
				glyph, stylePen = braille(colors)
				if glyph == '\u28ff' && stylePen.background == 0 {
					glyph = 0x2800 + brailleShades[stylePen.foreground]
				}
				if p.world.Monochrome && colors[0] != 0 && !slices.Contains(colors[:], 0) {
					if p.mixedLand(coords[:count], colors[:count]) || p.landEdge(coords[0], true) != 0 {
						glyph = '\u283f'
					}
				}
			default:
				glyph, stylePen = halfBlock(colors[0], colors[1])
				if p.world.Monochrome && colors[0] != 0 && colors[1] != 0 {
					glyph = shades[colors[0]]
					if p.mixedLand(coords[:count], colors[:count]) {
						glyph = '-'
					} else if edge := p.landEdge(coords[0], true); edge != 0 {
						glyph = edge
					}
				}
			}
		}
		if !p.world.Monochrome && current != stylePen {
			fg, bg := ink[stylePen.foreground], paper[stylePen.background]
			if light {
				switch stylePen.foreground {
				case 1:
					fg = "30"
				case 10:
					fg = "30"
				}
				if stylePen.background == 1 {
					bg = "40"
				}
			}
			row.WriteString("\x1b[" + fg + ";" + bg + "m")
			current = stylePen
		}
		row.WriteRune(glyph)
	}
	return strings.TrimRight(row.String(), " ")
}

func (p *Projection) regionAt(x, y int) int {
	if p.world.Region != nil {
		return p.world.Region(x, y)
	}
	if p.world.Owner != nil {
		return p.world.Owner(x, y)
	}
	return 0
}

func (p *Projection) mixedLand(coords [][2]int, colors []uint8) bool {
	region := p.regionAt(coords[0][0], coords[0][1])
	for i, c := range coords[1:] {
		if colors[i+1] != colors[0] || p.regionAt(c[0], c[1]) != region {
			return true
		}
	}
	return false
}

// Draw a boundary at a sample adjacent to another region. Coastlines
// already have their own shape and should never use the political glyphs.
func (p *Projection) landEdge(c [2]int, sameShade bool) rune {
	x, y := c[0], c[1]
	region := p.regionAt(x, y)
	if region == 0 {
		return 0
	}
	border := func(nx, ny int) bool {
		other := p.regionAt(nx, ny)
		return other != 0 && other != region &&
			(!sameShade || p.world.Sample(x, y) == p.world.Sample(nx, ny))
	}
	step := max(1, int(1/p.scale))
	switch {
	case border(x-step, y):
		return '|'
	case border(x, y-2*step):
		return '-'
	default:
		return 0
	}
}

func intFloor(x float64) int {
	i := int(x)
	if float64(i) > x {
		return i - 1
	}
	return i
}

func halfBlock(top, bottom uint8) (rune, pen) {
	switch {
	case top == 0 && bottom == 0:
		return ' ', pen{}
	case top == bottom:
		return '█', pen{top, 0}
	case top == 0:
		return '▄', pen{bottom, 0}
	default:
		return '▀', pen{top, bottom}
	}
}

func braille(dots [8]uint8) (rune, pen) {
	var counts [len(ink)]int
	for _, color := range dots {
		counts[color]++
	}
	var top, other uint8
	for i := 1; i < len(counts); i++ {
		if counts[i] > counts[top] || top == 0 && counts[i] > 0 {
			top = uint8(i)
		}
	}
	if top == 0 {
		return ' ', pen{}
	}
	// Leave all water dots on the terminal background. On solid land a
	// second color can carry a political border between Braille dots.
	if counts[0] == 0 {
		for i := 1; i < len(counts); i++ {
			if uint8(i) != top && counts[i] > counts[other] {
				other = uint8(i)
			}
		}
	}
	bits := [...]rune{1, 2, 4, 64, 8, 16, 32, 128}
	glyph := '\u2800'
	for i, color := range dots {
		if color != 0 && (other == 0 || color == top) {
			glyph |= bits[i]
		}
	}
	return glyph, pen{top, other}
}
