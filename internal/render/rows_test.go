package render

import (
	"bytes"
	"strings"
	"testing"
)

func TestDiffAndResize(t *testing.T) {
	var out bytes.Buffer
	var frame Rows
	if err := frame.Draw(&out, []string{"alpha", "beta"}, 80, 24); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\x1b[2J") {
		t.Fatal("initial draw did not clear the alternate screen")
	}
	out.Reset()
	if err := frame.Draw(&out, []string{"alpha", "beta"}, 80, 24); err != nil || out.Len() != 0 {
		t.Fatalf("unchanged frame emitted %d bytes: %v", out.Len(), err)
	}
	if err := frame.Draw(&out, []string{"alpha", "short"}, 80, 24); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "alpha") || !strings.Contains(out.String(), "\x1b[2;1H") {
		t.Fatal("one changed row did not produce one row update")
	}
	out.Reset()
	if err := frame.Draw(&out, []string{"alpha", "short"}, 120, 30); err != nil || !strings.Contains(out.String(), "\x1b[2J") {
		t.Fatalf("resize did not redraw: %v", err)
	}
}

func TestFitUnicodeAndControls(t *testing.T) {
	if got := Fit("日本🌿ABC", 7); got != "日本🌿A" {
		t.Fatalf("wide text = %q", got)
	}
	if got := Fit("e\u0301123", 2); got != "e\u03011" {
		t.Fatalf("combining text = %q", got)
	}
	if got := Fit("名\x1b]title\a\r\n\u009b\u009d\u2066", 40); strings.ContainsAny(got, "\x1b\a\r\n\u009b\u009d\u2066") || !strings.HasPrefix(got, "名") {
		t.Fatalf("control in label: %q", got)
	}
	if got := Fit("Имя\x1b[2J\n\u202e", 30); strings.ContainsAny(got, "\x1b\n\u202e") || !strings.HasPrefix(got, "Имя") {
		t.Fatalf("unsafe text = %q", got)
	}
}
