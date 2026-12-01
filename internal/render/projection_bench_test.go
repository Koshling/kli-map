package render

import "testing"

func BenchmarkAtlasProjection(b *testing.B) {
	var bounds MapBounds
	bounds.Include(0, 0)
	bounds.Include(255, 127)
	sample := func(x, y int) uint8 {
		if x < 0 || y < 0 || x >= 256 || y >= 128 {
			return 0
		}
		return uint8(1 + (x/16+y/32)%8)
	}
	world := Map{Bounds: bounds, Sample: sample, Owner: func(x, y int) int { return int(sample(x, y)) }}
	for _, style := range []MapStyle{HalfBlock, ASCII, Braille} {
		b.Run(string(style), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				world.Rows(100, 30, style)
			}
		})
	}
}
