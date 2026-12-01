package main

import (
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
