package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAtlasSurveyPreviews(t *testing.T) {
	v := testVolume(t)
	makeDir := func(name string) string {
		t.Helper()
		p := filepath.Join(v.root, name)
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	makeDir("empty")
	zero := makeDir("zero")
	write(t, filepath.Join(zero, "zero.dat"), "")
	left := makeDir("left")
	right := makeDir("right")
	write(t, filepath.Join(left, "a.txt"), "4321")
	if err := os.Link(filepath.Join(left, "a.txt"), filepath.Join(right, "b.txt")); err != nil {
		t.Fatal(err)
	}
	ordinary := Scan(t.Context(), v, v.Root(), Logical, nil)
	view := ScanAtlas(t.Context(), v, v.Root(), Logical, nil)
	if view.Current != ordinary.Current || view.Visited != ordinary.Visited || len(view.Previews) != 4 {
		t.Fatalf("preview survey changed root measurements or visitation")
	}
	var sum uint64
	for _, preview := range view.Previews {
		sum += preview.Current.Bytes
		if preview.Current.State != Complete || preview.Limited {
			t.Fatalf("unexpected preview status in %s", preview.Current.Name)
		}
		switch preview.Current.Name {
		case "empty":
			if len(preview.Children) != 0 {
				t.Fatal("empty directory has children")
			}
		case "zero":
			if len(preview.Children) != 1 || preview.Children[0].Bytes != 0 {
				t.Fatal("zero-byte file should still be surveyed")
			}
		case "left", "right":
			if len(preview.Children) != 1 || preview.Children[0].Bytes != preview.Current.Bytes {
				t.Fatal("hard-link contribution differs between parent and preview")
			}
		}
	}
	if sum != 4 {
		t.Fatalf("hard link counted incorrectly: %d bytes", sum)
	}
	info, err := DirectoryDetail(t.Context(), v, v.Root().child("empty"), Logical)
	if err != nil || info.Modified.IsZero() {
		t.Fatalf("directory modification time missing: %v", err)
	}
}

func TestLimitedAtlasRetainsLargestAndCountsAliasesOnce(t *testing.T) {
	v := testVolume(t)
	dir := filepath.Join(v.root, "continent")
	mkdir(t, dir)
	for i := range previewEntries + 20 {
		write(t, filepath.Join(dir, fmt.Sprintf("small-%03d", i)), "x")
	}
	large := filepath.Join(dir, "z-large")
	write(t, large, strings.Repeat("x", 1024))
	if err := os.Link(large, filepath.Join(dir, "y-alias")); err != nil {
		t.Fatal(err)
	}
	view := ScanAtlas(t.Context(), v, v.Root(), Logical, nil)
	if len(view.Previews) != 1 {
		t.Fatal("missing preview")
	}
	sub := view.Previews[0]
	if !sub.Limited || len(sub.Children) != previewEntries || sub.Current.Bytes != 1024+previewEntries+20 || childrenByName(sub)["y-alias"].Bytes != 1024 {
		t.Fatalf("incorrect bounded preview: bytes=%d retained=%d", sub.Current.Bytes, len(sub.Children))
	}
}

func TestLargeBoundedSummary(t *testing.T) {
	var h entryHeap
	var view Snapshot
	const limit = 4096
	for i := range 500000 {
		at := len(view.Children)
		view.Children = append(view.Children, Territory{Bytes: uint64(i)})
		h.keep(&view, at, limit)
	}
	if !view.Limited || len(view.Children) != limit || h.nodes[h.slots[0]].Bytes != 500000-limit {
		t.Fatal("large summary omitted a larger entry")
	}
}

func TestAtlasRootMatchesFullSurvey(t *testing.T) {
	v := testVolume(t)
	for i := range 4100 {
		write(t, filepath.Join(v.root, fmt.Sprintf("tiny-%04d", i)), "x")
	}
	path := filepath.Join(v.root, "z-large")
	write(t, path, strings.Repeat("x", 4096))
	if err := os.Link(path, filepath.Join(v.root, "a-owner")); err != nil {
		t.Fatal(err)
	}
	full := Scan(t.Context(), v, v.Root(), Logical, nil)
	atlas := ScanAtlas(t.Context(), v, v.Root(), Logical, nil)
	if !atlas.Limited || atlas.ChildCount != len(full.Children) || len(atlas.Children) != 4096 || atlas.Current != full.Current || atlas.Visited != full.Visited {
		t.Fatalf("root counts=%d retained=%d atlas bytes=%d reference=%d", atlas.ChildCount, len(atlas.Children), atlas.Current.Bytes, full.Current.Bytes)
	}
	if got := childrenByName(atlas)["a-owner"]; got.Bytes != 4096 || !got.Shared {
		t.Fatalf("link owner=%+v", got)
	}
}

func BenchmarkAtlasWideSurvey(b *testing.B) {
	v := testVolume(b)
	for i := range 8192 {
		write(b, filepath.Join(v.root, fmt.Sprintf("entry-%05d", i)), "x")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		view := ScanAtlas(b.Context(), v, v.Root(), Logical, nil)
		if view.Current.Bytes != 8192 || view.Current.State != Complete {
			b.Fatal("incomplete wide survey")
		}
		b.ReportMetric(float64(len(view.Children)), "retained/op")
	}
}
