package backend

import (
	"os"
	"path/filepath"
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
