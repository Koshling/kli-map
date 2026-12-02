package render

import (
	"slices"
	"strings"
	"testing"
)

func TestProjectionHitsAndLabels(t *testing.T) {
	var bounds MapBounds
	bounds.Include(0, 0)
	bounds.Include(19, 9)
	world := Map{Bounds: bounds, Owner: func(x, y int) int {
		if x < 0 || x >= 20 || y < 0 || y >= 10 {
			return 0
		}
		if y < 5 {
			return 1
		}
		return 2
	}, Sample: func(x, y int) uint8 { return 3 }}
	world.Labels = []MapLabel{{1, 12, 2, "海🗺 e\u0301\x1bAlpha"}, {2, 12, 8, "Beta"}}
	world.Marks = []MapMark{{0, 0, 2, 3}, {0, 0, 3, 4}}
	for _, style := range []MapStyle{HalfBlock, ASCII, Braille} {
		p := world.Project(41, 15, style, 1)
		x, y := p.Point(0, 0)
		hits := p.Hits(x, y, nil)
		if len(hits) < 2 || !slices.Equal(hits[:2], []int{3, 4}) {
			t.Fatalf("%s lost marker owners: %v", style, hits)
		}
		if len(p.Hits(0, 0, nil)) != 0 {
			t.Fatalf("%s water selected an object", style)
		}
		hits = p.Hits(p.Width/2, p.Height/2, nil)
		if style != ASCII && !slices.Equal(hits, []int{1, 2}) {
			t.Fatalf("%s ambiguous cell returned %v", style, hits)
		}
		if len(p.labels) != 2 {
			t.Fatalf("%s placed %d labels", style, len(p.labels))
		}
		for at, label := range p.labels {
			for i := range label.width {
				hits := p.Hits(at%p.Width+i, at/p.Width, nil)
				if len(hits) != 1 || hits[0] != label.owner {
					t.Fatalf("%s label selects %v, want %d", style, hits, label.owner)
				}
			}
		}
		rows := p.Rows(-1, -1, 0, false)
		if strings.Contains(strings.Join(rows, ""), "\x1bAlpha") {
			t.Fatal("unsanitized label")
		}
		moved := p.Rows(0, 0, 0, false)
		if rows[0] == moved[0] || !slices.Equal(rows[1:], moved[1:]) {
			t.Fatal("moving over water should change only the cursor row")
		}
	}
}

func TestFreeAndGroupedANSI(t *testing.T) {
	var bounds MapBounds
	bounds.Include(0, 0)
	bounds.Include(19, 9)
	for _, style := range []MapStyle{HalfBlock, ASCII, Braille} {
		for _, light := range []bool{false, true} {
			world := Map{Bounds: bounds, Sample: func(x, y int) uint8 {
				switch {
				case x < 0 || y < 0 || x >= 20 || y >= 10:
					return 0
				case x < 10:
					return 1
				default:
					return 11
				}
			}}
			frame := strings.Join(world.Project(26, 7, style, 0).Rows(-1, -1, 0, light), "\n")
			free := "\x1b[97;"
			if light {
				free = "\x1b[30;"
			}
			if !strings.Contains(frame, free) || !strings.Contains(frame, "\x1b[37;") {
				t.Errorf("%s light=%t lacks distinct ANSI free and grouped colors", style, light)
			}
		}
	}
}

func TestMonochromeBoundariesAndCoasts(t *testing.T) {
	var bounds MapBounds
	bounds.Include(0, 0)
	bounds.Include(19, 9)
	region := func(x, y int) int {
		switch {
		case x < 0 || y < 0 || x >= 20 || y >= 10:
			return 0
		case x < 10:
			return 1
		default:
			return 2
		}
	}
	world := Map{Bounds: bounds, Monochrome: true, Region: region, Sample: func(x, y int) uint8 {
		if region(x, y) != 0 {
			return 3
		}
		return 0
	}}
	for _, style := range []MapStyle{HalfBlock, ASCII, Braille} {
		p := world.Project(25, 7, style, 0)
		row := []rune(p.Rows(-1, -1, 0, false)[3])
		x, _ := p.Point(10, 4)
		coast, _ := p.Point(0, 4)
		mark := '|'
		if style == Braille {
			mark = '\u283f'
		}
		if row[coast] == mark || !slices.Contains(row[x-1:x+2], mark) {
			t.Errorf("%s did not distinguish a same-texture political border from the coast", style)
		}
	}
}
