package terminal

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

type keyParser struct {
	escape uint8
	args   [48]byte
	length int
	utf    [utf8.UTFMax]byte
	used   int
	paste  bool
}

func (p *keyParser) feed(b byte) Event {
	switch p.escape {
	case 1:
		p.escape, p.length = 0, 0
		if b == '[' || b == 'O' {
			p.escape = 2
		} else if b == 27 {
			p.escape = 1
			if !p.paste {
				return Event{Key: 27}
			}
		}
		return Event{}
	case 2:
		if b >= 0x40 && b <= 0x7e {
			p.escape = 0
			return p.sequence(b, string(p.args[:p.length]))
		}
		if p.length == len(p.args) {
			p.escape = 3
			return Event{}
		}
		p.args[p.length] = b
		p.length++
		return Event{}
	case 3:
		if b >= 0x40 && b <= 0x7e {
			p.escape = 0
		}
		return Event{}
	}
	if b == 27 {
		p.escape, p.used = 1, 0
		return Event{}
	}
	if b < utf8.RuneSelf {
		p.used = 0
		return p.text(rune(b))
	}
	if utf8.RuneStart(b) {
		p.used = 0
	} else if p.used == 0 {
		return Event{}
	}
	p.utf[p.used] = b
	p.used++
	if !utf8.FullRune(p.utf[:p.used]) {
		return Event{}
	}
	key, _ := utf8.DecodeRune(p.utf[:p.used])
	p.used = 0
	return p.text(key)
}

func (p *keyParser) text(key rune) Event {
	if p.paste && unicode.IsControl(key) {
		return Event{}
	}
	return Event{Key: key, Paste: p.paste}
}

func (p *keyParser) sequence(final byte, args string) Event {
	if final == '~' {
		switch args {
		case "200":
			p.paste = true
		case "201":
			p.paste = false
		}
	}
	if p.paste {
		return Event{}
	}
	if final >= 'A' && final <= 'D' && !strings.HasPrefix(args, "<") {
		return Event{Key: [...]rune{Up, Down, Right, Left}[final-'A']}
	}
	if final != 'M' || !strings.HasPrefix(args, "<") {
		return Event{}
	}
	parts := strings.Split(args[1:], ";")
	if len(parts) != 3 {
		return Event{}
	}
	b, bErr := strconv.Atoi(parts[0])
	x, xErr := strconv.Atoi(parts[1])
	y, yErr := strconv.Atoi(parts[2])
	if bErr != nil || xErr != nil || yErr != nil || b < 0 || x <= 0 || y <= 0 {
		return Event{}
	}
	var action Pointer
	switch {
	case b&32 != 0:
		action = Move
	case b&64 != 0:
		switch b & 3 {
		case 0:
			action = ZoomIn
		case 1:
			action = ZoomOut
		}
	case b&3 == 0:
		action = Select
	case b&3 == 2:
		action = Inspect
	}
	if action == 0 {
		return Event{}
	}
	return Event{Pointer: action, X: x - 1, Y: y - 1}
}

type utf16Input struct{ high rune }

func (p *utf16Input) feed(unit uint16) rune {
	key := rune(unit)
	if key >= 0xd800 && key <= 0xdbff {
		p.high = key
		return 0
	}
	high := p.high
	p.high = 0
	if key >= 0xdc00 && key <= 0xdfff {
		return utf16.DecodeRune(high, key)
	}
	return key
}
