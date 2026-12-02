package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeedSettings(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "kli-map", "seed")
	if seed := loadSeed(filename, 42); seed != 42 {
		t.Fatal("absent seed should use the default")
	}
	for _, seed := range []uint64{0, ^uint64(0)} {
		if err := saveSeed(filename, seed); err != nil {
			t.Fatal(err)
		}
		if got := loadSeed(filename, 42); got != seed {
			t.Fatalf("read seed %d, want %d", got, seed)
		}
	}
	if err := os.WriteFile(filename, []byte(strings.Repeat(" ", 64)+"1"), 0600); err != nil {
		t.Fatal(err)
	}
	if seed := loadSeed(filename, 42); seed != 42 {
		t.Fatal("oversized seed file should use the default")
	}
}

func TestSyntheticLaunchModes(t *testing.T) {
	var out, diagnostics bytes.Buffer
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--preview=80x24", "--no-color"}, "KLI / MAP"},
		{[]string{"--preview=80x24", "--file-demo", "--no-color"}, "KLI-MAP"},
		{[]string{"--demo", "--list"}, "SYNTHETIC DEMO"},
		{[]string{"--preview=80x24", "--scene=region", "--no-cache", "--no-color"}, "Region / Mainland / Archives/Atlas"},
	} {
		out.Reset()
		if err := run(t.Context(), tc.args, &out, &diagnostics); err != nil || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "\x1b") {
			t.Fatalf("launch %v: %v", tc.args, err)
		}
	}
	for _, args := range [][]string{{"--geometry=invalid"}, {"--size=invalid"}, {"--refresh=29s"}, {"--preview=4x2"}, {"--style=invalid"}, {"--preview=80x24", "--list"}} {
		if err := run(t.Context(), args, &out, &diagnostics); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestFlagDiagnosticsDoNotPrintRawArguments(t *testing.T) {
	var out, diagnostics bytes.Buffer
	if err := run(t.Context(), []string{"--bad\x1b]0;title\a"}, &out, &diagnostics); err == nil {
		t.Fatal("invalid flag accepted")
	}
	if strings.ContainsAny(diagnostics.String(), "\x1b\a") {
		t.Fatal("flag diagnostics wrote terminal controls from argv")
	}
}

func TestMinimumAtlasPreviewShowsMapAndDemoLabel(t *testing.T) {
	var out, diagnostics bytes.Buffer
	if err := run(t.Context(), []string{"--preview=40x10", "--no-color"}, &out, &diagnostics); err != nil {
		t.Fatal(err)
	}
	frame := out.String()
	if strings.Count(frame, "\n") != 10 || !strings.Contains(frame, "SYNTHETIC DEMO") ||
		!strings.Contains(frame, "Q quit") || strings.Contains(frame, "Resize terminal") {
		t.Fatalf("incomplete minimum-size preview: %q", frame)
	}
}
