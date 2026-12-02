// Package render writes styled rows to an ANSI terminal.
package render

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode"
)

// Rows uses the changed-row approach from KLI-Netwatch's dashboard.
type Rows struct {
	previous      []string
	width, height int
}

func (r *Rows) Draw(out io.Writer, rows []string, width, height int) error {
	full := r.previous == nil || r.width != width || r.height != height || len(r.previous) != len(rows)
	var frame strings.Builder
	if full {
		frame.WriteString("\x1b[0m\x1b[2J")
	}
	for i, row := range rows {
		if !full && row == r.previous[i] {
			continue
		}
		fmt.Fprintf(&frame, "\x1b[%d;1H\x1b[0m\x1b[K%s\x1b[0m", i+1, row)
	}
	if frame.Len() == 0 {
		return nil
	}
	n, err := io.WriteString(out, frame.String())
	if err != nil {
		return err
	}
	if n != frame.Len() {
		return io.ErrShortWrite
	}
	r.previous = append(r.previous[:0], rows...)
	r.width, r.height = width, height
	return nil
}

// Fit removes controls from untrusted text and clips it to available columns.
func Fit(text string, columns int) string {
	fitted, _ := fit(text, columns)
	return fitted
}

// FitWidth returns the sanitized string and its estimated column count.
func FitWidth(text string, columns int) (string, int) { return fit(text, columns) }

func Pad(text string, columns int) string {
	fitted, used := fit(text, columns)
	return fitted + strings.Repeat(" ", max(0, columns-used))
}

func fit(text string, columns int) (string, int) {
	if columns <= 0 {
		return "", 0
	}
	var b strings.Builder
	used := 0
	for _, c := range text {
		switch {
		case unicode.IsControl(c) || c == '\u2028' || c == '\u2029':
			c = '�'
		case unicode.Is(unicode.Cf, c) && c != '\u200c' && c != '\u200d':
			c = '�'
		}
		width := runeWidth(c)
		if width > 0 && used+width > columns {
			break
		}
		if used == 0 && width == 0 {
			continue
		}
		b.WriteRune(c)
		used += width
	}
	return strings.TrimRight(b.String(), "\u200c\u200d"), used
}

// Common East Asian wide blocks and emoji are reserved two columns. Combining
// marks and joiners are retained. The final glyph width belongs to the terminal.
func runeWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == '\u200c' || r == '\u200d' {
		return 0
	}
	switch {
	case r >= 0x1100 && r <= 0x115f, r == 0x2329, r == 0x232a,
		r >= 0x2e80 && r <= 0xa4cf && r != 0x303f,
		r >= 0xac00 && r <= 0xd7a3, r >= 0xf900 && r <= 0xfaff,
		r >= 0xfe10 && r <= 0xfe19, r >= 0xfe30 && r <= 0xfe6f,
		r >= 0xff01 && r <= 0xff60, r >= 0xffe0 && r <= 0xffe6,
		r >= 0x1f000 && r <= 0x1faff, r >= 0x20000 && r <= 0x3fffd:
		return 2
	}
	return 1
}

func Styled(code, text string) string {
	if text == "" {
		return ""
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

var sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")

// WithoutColor removes the styling produced by this package.
func WithoutColor(rows []string) {
	for i, row := range rows {
		rows[i] = sgr.ReplaceAllString(row, "")
	}
}

func Progress(width int, used, total uint64, coloredFree bool) string {
	width = max(0, width)
	if width == 0 {
		return ""
	}
	if total == 0 {
		return strings.Repeat("·", width)
	}
	halves := int(float64(min(used, total)) / float64(total) * float64(2*width))
	full := strings.Repeat("█", halves/2)
	if coloredFree {
		bar := Styled("36", full)
		if halves%2 == 1 {
			bar += Styled("36;47", "▌")
		}
		return bar + Styled("37", strings.Repeat("█", width-(halves+1)/2))
	}
	if halves%2 == 1 {
		full += "▌"
	}
	return Styled("36", full) + strings.Repeat("·", width-(halves+1)/2)
}
