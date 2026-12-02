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
