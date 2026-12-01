package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testVolume(t testing.TB) Volume {
	root := t.TempDir()
	return Volume{ID: "test", Name: root, root: root}
}

func mkdir(t testing.TB, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
}

func write(t testing.TB, path, value string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func childrenByName(s Snapshot) map[string]Territory {
	out := make(map[string]Territory, len(s.Children))
	for _, child := range s.Children {
		out[child.Name] = child
	}
	return out
}

func TestScanAggregateRefreshAndDetail(t *testing.T) {
	v := testVolume(t)
	a, z := filepath.Join(v.root, "a"), filepath.Join(v.root, "z")
	mkdir(t, a)
	mkdir(t, z)
	mkdir(t, filepath.Join(v.root, "empty"))
	write(t, filepath.Join(z, "data"), "123456789")
	if err := os.Link(filepath.Join(z, "data"), filepath.Join(a, "硬連結")); err != nil {
		t.Fatalf("create hard link: %v", err)
	}
	file := filepath.Join(a, "обычный🌿.txt")
	write(t, file, "1234")

	s := Scan(t.Context(), v, v.Root(), Logical, nil)
	children := childrenByName(s)
	if s.Current.State != Complete || s.Current.Bytes != 13 || children["a"].Bytes != 13 || children["z"].Bytes != 0 {
		t.Fatalf("aggregate = %+v", s)
	}
	if empty := children["empty"]; empty.State != Complete || empty.Bytes != 0 {
		t.Fatalf("empty state = %+v", empty)
	}
	if children["a"].Shared || children["a"].Parent != v.Root() {
		t.Fatalf("directory attributes = %+v", children["a"])
	}
	inside := Scan(t.Context(), v, children["a"].ID, Logical, nil)
	if inside.Current.Bytes != 13 || len(inside.Children) != 2 {
		t.Fatalf("nested aggregate = %+v", inside)
	}
	unicodeFile := childrenByName(inside)["обычный🌿.txt"]
	info, err := Detail(t.Context(), v, unicodeFile.ID, Logical)
	if err != nil || info.Name != "обычный🌿.txt" || info.Bytes != 4 || info.Links != 1 {
		t.Fatalf("file detail = %+v, %v", info, err)
	}
	allocated, err := Detail(t.Context(), v, unicodeFile.ID, Allocated)
	if err != nil || allocated.Bytes > 1024*1024 {
		t.Fatalf("allocated file detail = %+v, %v", allocated, err)
	}
	write(t, file, "123456")
	refreshed := Scan(t.Context(), v, v.Root(), Logical, nil)
	if refreshed.Current.Bytes != 15 || childrenByName(refreshed)["a"].ID != children["a"].ID {
		t.Fatalf("refreshed aggregate = %+v", refreshed)
	}
}

func TestScanLargeAndDeep(t *testing.T) {
	v := testVolume(t)
	path := v.root
	for range 100 {
		path = filepath.Join(path, "d")
	}
	mkdir(t, path)
	for i := range 600 {
		write(t, filepath.Join(path, fmt.Sprintf("f%04d", i)), "123")
	}
	s := Scan(t.Context(), v, v.Root(), Logical, nil)
	if s.Current.State != Complete || s.Current.Bytes != 1800 || s.Visited != 700 || len(s.Children) != 1 {
		t.Fatalf("deep scan = %+v", s)
	}
}

func TestScanCanceledWithPartialData(t *testing.T) {
	v := testVolume(t)
	for i := range 12 {
		write(t, filepath.Join(v.root, fmt.Sprint(i)), "123")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var partial Snapshot
	s := Scan(ctx, v, v.Root(), Logical, func(p Snapshot) {
		if p.Visited == 0 {
			return
		}
		partial = p
		cancel()
	})
	if partial.Current.State != Scanning || s.Current.State != Canceled || s.Visited == 0 || s.Visited >= 12 {
		t.Fatalf("partial = %+v, canceled = %+v", partial, s)
	}
	if len(partial.Children) != 12 || partial.Current.Bytes != 3 || partial.Children[1].State != Unexplored {
		t.Fatalf("partial data = %+v", partial)
	}
}

func TestFilesDisappearDuringScan(t *testing.T) {
	v := testVolume(t)
	for i := range 12 {
		write(t, filepath.Join(v.root, fmt.Sprint(i)), "123")
	}
	s := Scan(t.Context(), v, v.Root(), Logical, func(p Snapshot) {
		if p.Visited != 1 {
			return
		}
		for i := range 12 {
			name := fmt.Sprint(i)
			if name != p.Children[0].Name {
				if err := os.Remove(filepath.Join(v.root, name)); err != nil {
					t.Fatal(err)
				}
			}
		}
	})
	if s.Current.State != Partial || s.Issues != 11 || s.Current.Bytes != 3 {
		t.Fatalf("scan after files disappeared = %+v", s)
	}
}

func TestStatesAndTargets(t *testing.T) {
	err := fmt.Errorf("scan child: %w", os.ErrPermission)
	if got := childState(Directory, err, true, false); got != Unavailable {
		t.Fatalf("direct denial state = %s", got)
	}
	if got := childState(Directory, nil, true, false); got != Partial {
		t.Fatalf("descendant denial state = %s", got)
	}
	if got := childState(Link, nil, false, false); got != Excluded {
		t.Fatalf("skipped state = %s", got)
	}
	v := testVolume(t)
	for _, path := range []string{"..", "dir/../sibling", "/absolute", "dir//name", "dir/\x00"} {
		s := Scan(t.Context(), v, ID{Volume: v.ID, Path: path}, Logical, nil)
		if s.Current.State != Unavailable || !strings.Contains(s.Issue, "invalid territory") {
			t.Fatalf("target %q: %+v", path, s)
		}
	}
	_, err = Detail(t.Context(), v, ID{Volume: v.ID, Path: "missing"}, Logical)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
}

func BenchmarkScan4096Files(b *testing.B) {
	v := testVolume(b)
	for i := range 64 {
		dir := filepath.Join(v.root, fmt.Sprint(i))
		mkdir(b, dir)
		for j := range 64 {
			write(b, filepath.Join(dir, fmt.Sprint(j)), "data")
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		s := Scan(context.Background(), v, v.Root(), Logical, nil)
		if s.Current.Bytes != 16384 || s.Current.State != Complete {
			b.Fatalf("scan = %+v", s.Current)
		}
	}
}
