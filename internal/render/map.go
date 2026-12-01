package render

import "strings"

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
	Focus bool
}

type Map struct {
	Bounds MapBounds
	Sample func(x, y int) uint8
	Marks  []MapMark
}

type pen struct{ foreground, background uint8 }

var ink = [...]string{"39", "97", "36", "32", "33", "35", "31", "34", "91", "90", "96"}
var paper = [...]string{"49", "107", "46", "42", "43", "45", "41", "44", "101", "100", "106"}
var shades = [...]rune{' ', '.', 'a', 'b', 'c', 'd', 'e', 'f', '?', ':', '+'}

func (m Map) Rows(width, height int, style MapStyle) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	rows := make([]string, height)
	if !m.Bounds.valid {
		return rows
	}
	// A typical monospace glyph is twice as tall as it is wide. Every style
	// uses the very same viewport in world units.
	scale := min(float64(max(1, width-6))/float64(m.Bounds.Width()), float64(max(1, height-2)*2)/float64(m.Bounds.Height()))
	scale = min(scale, 2)
	midX := float64(m.Bounds.MinX+m.Bounds.MaxX) / 2
	midY := float64(m.Bounds.MinY+m.Bounds.MaxY) / 2
	gridX := func(x float64) int { return intFloor(midX + (x-float64(width)/2)/scale) }
	gridY := func(y float64) int { return intFloor(midY + (y-float64(height)/2)*2/scale) }
	markers := make(map[int]MapMark, len(m.Marks))
	for _, mark := range m.Marks {
		x := intFloor((float64(mark.X)+.5-midX)*scale + float64(width)/2)
		y := intFloor((float64(mark.Y)+.5-midY)*scale/2 + float64(height)/2)
		if x >= 0 && x < width && y >= 0 && y < height {
			p := y*width + x
			if _, ok := markers[p]; !ok || mark.Focus {
				markers[p] = mark
			}
		}
	}
	for y := range height {
		var row strings.Builder
		row.Grow(width)
		var current pen
		for x := range width {
			var glyph rune
			var stylePen pen
			fX, fY := float64(x), float64(y)
			if mark, ok := markers[y*width+x]; ok {
				glyph, stylePen = '*', pen{mark.Color, 0}
				if mark.Focus {
					glyph, stylePen = '+', pen{10, 0}
				}
			} else {
				switch style {
				case ASCII:
					color := m.Sample(gridX(fX+.5), gridY(fY+.5))
					glyph, stylePen = shades[color], pen{color, 0}
				case Braille:
					var dots [8]uint8
					for i := range dots {
						dots[i] = m.Sample(gridX(fX+.25+.5*float64(i/4)), gridY(fY+.125+.25*float64(i%4)))
					}
					glyph, stylePen = braille(dots)
				default:
					top := m.Sample(gridX(fX+.5), gridY(fY+.25))
					bottom := m.Sample(gridX(fX+.5), gridY(fY+.75))
					glyph, stylePen = halfBlock(top, bottom)
				}
			}
			if current != stylePen {
				row.WriteString("\x1b[" + ink[stylePen.foreground] + ";" + paper[stylePen.background] + "m")
				current = stylePen
			}
			row.WriteRune(glyph)
		}
		rows[y] = strings.TrimRight(row.String(), " ")
	}
	return rows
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
