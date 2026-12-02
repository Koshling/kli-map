package frontend

import (
	"io"
	"kli-map/internal/terminal"
	"regexp"
	"strings"
	"testing"
	"time"

	"kli-map/internal/backend"
)

func receive(t *testing.T, a *app) {
	t.Helper()
	select {
	case r := <-a.result:
		a.accept(r)
	case <-time.After(time.Second):
		t.Fatal("worker timed out")
	}
}

func TestDemoNavigationRefreshAndCancellation(t *testing.T) {
	a := app{mode: backend.Logical, demo: true, pending: &request{kind: discover}}
	a.start(t.Context())
	receive(t, &a)
	if a.count() != 2 || a.busy() {
		t.Fatalf("volumes = %+v", a.volumes)
	}
	a.key('\r')
	a.start(t.Context())
	receive(t, &a)
	if a.target.Volume != "demo-0" || !a.view.Synthetic || a.view.Current.State != backend.Partial {
		t.Fatalf("opened demo = %+v", a.view)
	}
	a.key('r')
	a.start(t.Context())
	receive(t, &a)
	a.start(t.Context())
	receive(t, &a)
	if a.target.Volume != "demo-0" || !a.view.Synthetic {
		t.Fatalf("refresh lost current territory: %+v", a.target)
	}
	a.key('\r')
	a.start(t.Context())
	a.key(27)
	receive(t, &a)
	if a.view.Current.State != backend.Canceled || a.message != "Canceled" || a.busy() {
		t.Fatalf("stale worker replaced canceled view: %+v", a.view)
	}
	a.key(8)
	a.start(t.Context())
	receive(t, &a)
	a.key(8)
	if a.target.Volume != "" || a.count() != 2 {
		t.Fatalf("back to volumes = %+v", a.target)
	}
}

func TestLayoutAtResizeAndControlCharacters(t *testing.T) {
	ansi := regexp.MustCompile("\x1b\\[[0-9;]*m")
	a := app{mode: backend.Allocated, demo: true, volumes: backend.DemoVolumes()}
	a.volumes[0].Name = "A\x1b]0;title\a 日本語"
	for _, dims := range [][2]int{{120, 30}, {80, 24}, {61, 12}, {45, 10}, {5, 1}} {
		rows := a.rows(dims[0], dims[1], 0)
		if len(rows) == 0 || len(rows) > dims[1] {
			t.Fatalf("unexpected rows at %v: %d", dims, len(rows))
		}
		for _, row := range rows {
			plain := ansi.ReplaceAllString(row, "")
			if strings.ContainsAny(plain, "\x1b\a\r\n") {
				t.Fatalf("unescaped control in %q", plain)
			}
			// This fixture has three known two-column runes.
			width := len([]rune(plain)) + strings.Count(plain, "日") + strings.Count(plain, "本") + strings.Count(plain, "語")
			if width >= dims[0] {
				t.Fatalf("row wraps at %v: %q, width %d", dims, plain, width)
			}
		}
	}
	if !strings.Contains(a.rows(80, 24, 0)[0], "SYNTHETIC DEMO") {
		t.Fatal("synthetic marker missing")
	}
}

func TestRunExitAndInputClosure(t *testing.T) {
	for _, key := range []rune{'q', 3, 0} {
		events := make(chan terminal.Event, 1)
		if key != 0 {
			events <- terminal.Event{Key: key}
		}
		close(events)
		session := &terminal.Session{Events: events, Size: func() (int, int, error) { return 80, 24, nil }}
		err := Run(t.Context(), session, io.Discard, backend.Logical, Options{Demo: true})
		if (err != nil) != (key == 0) {
			t.Fatalf("key %d: %v", key, err)
		}
	}
}
