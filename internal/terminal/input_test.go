package terminal

import (
	"slices"
	"strings"
	"testing"
)

func TestInputUnicodeAndPointer(t *testing.T) {
	var parser keyParser
	var events []Event
	text := "я写真e\u0301🗺"
	raw := text + "\x1b[A\x1b[<35;12;4M\x1b[<0;12;4M\x1b[<0;12;4m\x1b[<64;12;4M\x1b[<65;12;4M\x1b[200~q\n\x1b[201~"
	for _, b := range []byte(raw) {
		if event := parser.feed(b); event != (Event{}) {
			events = append(events, event)
		}
	}
	var want []Event
	for _, key := range text {
		want = append(want, Event{Key: key})
	}
	want = append(want, Event{Key: Up}, Event{Pointer: Move, X: 11, Y: 3},
		Event{Pointer: Select, X: 11, Y: 3}, Event{Pointer: ZoomIn, X: 11, Y: 3},
		Event{Pointer: ZoomOut, X: 11, Y: 3}, Event{Key: 'q', Paste: true})
	if !slices.Equal(events, want) {
		t.Fatalf("decoded %v, want %v", events, want)
	}
	for _, b := range []byte("\x1b[<" + strings.Repeat("9", 80) + "M") {
		if event := parser.feed(b); event != (Event{}) {
			t.Fatal("oversized pointer packet emitted an event")
		}
	}
	if event := parser.feed('a'); event.Key != 'a' {
		t.Fatal("parser did not recover")
	}
}

func TestUTF16Input(t *testing.T) {
	var input utf16Input
	for _, test := range []struct {
		unit uint16
		want rune
	}{{0xd83d, 0}, {0xddfa, '🗺'}, {0x044f, 'я'}, {0x0301, '\u0301'}, {0xdcff, '�'}} {
		if got := input.feed(test.unit); got != test.want {
			t.Errorf("%04x decoded as %U, want %U", test.unit, got, test.want)
		}
	}
}
