package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSurveyCacheRoundTrip(t *testing.T) {
	v := testVolume(t)
	sub := filepath.Join(v.root, "写真")
	mkdir(t, sub)
	write(t, filepath.Join(sub, "city"), "city")
	write(t, filepath.Join(v.root, "zero"), "")
	if err := os.Link(filepath.Join(sub, "city"), filepath.Join(v.root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []SizeMode{Logical, Allocated} {
		t.Run(string(mode), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cache", "survey.jsonl")
			cache := SurveyCache{file: path, mode: mode}
			original := ScanAtlas(t.Context(), v, v.Root(), mode, nil)
			if original.Current.State != Complete || original.Current.Bytes == 0 {
				t.Fatalf("fixture survey incomplete: %v", original.Issue)
			}
			volumes := []Volume{v}
			if err := cache.Save(volumes, map[ID]Snapshot{v.Root(): original}); err != nil {
				t.Fatal(err)
			}
			// Live free space can change without rejecting the estimate.
			live := v
			live.Space.Free++
			got := cache.Load(t.Context(), []Volume{live})[v.Root()]
			if !got.Cached || got.Mode != mode || !got.SurveyedAt.Equal(original.SurveyedAt) ||
				got.Current != original.Current || got.ChildCount != original.ChildCount ||
				len(got.Previews) != 1 || !got.Previews[0].Cached || got.Previews[0].LeafComplete ||
				got.Previews[0].Current != original.Previews[0].Current ||
				got.Previews[0].Children[0] != original.Previews[0].Children[0] {
				t.Fatalf("broken cache round trip: %+v", got)
			}
			changed := v
			changed.mountParameters = "changed"
			wrongMode := Allocated
			if mode == Allocated {
				wrongMode = Logical
			}
			wrong := SurveyCache{file: path, mode: wrongMode}
			if len(cache.Load(t.Context(), []Volume{changed})) != 0 ||
				len(cache.Load(t.Context(), nil)) != 0 || len(wrong.Load(t.Context(), volumes)) != 0 {
				t.Fatal("loaded a missing or changed volume, or the wrong measurement mode")
			}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			if len(cache.Load(canceled, volumes)) != 0 {
				t.Fatal("loaded a canceled cache request")
			}
			if err := cache.Save(volumes, nil); err != nil {
				t.Fatal(err)
			}
			if len(cache.Load(t.Context(), volumes)) != 0 {
				t.Fatal("atomic replacement retained cleared data")
			}
		})
	}
}

func TestSurveyCacheBoundsAndValidation(t *testing.T) {
	v := testVolume(t)
	child := filepath.Join(v.root, "directory")
	mkdir(t, child)
	for i := range cacheRootEntries + 1 {
		write(t, filepath.Join(v.root, fmt.Sprintf("root-%03d", i)), "x")
	}
	for i := range cachePreviewEntries + 1 {
		write(t, filepath.Join(child, fmt.Sprintf("child-%03d", i)), "y")
	}
	path := filepath.Join(t.TempDir(), "survey.jsonl")
	cache := SurveyCache{file: path, mode: Logical}
	volumes := []Volume{v}
	fresh := ScanAtlas(t.Context(), v, v.Root(), Logical, nil)
	save := func() {
		t.Helper()
		if err := cache.Save(volumes, map[ID]Snapshot{v.Root(): fresh}); err != nil {
			t.Fatal(err)
		}
	}
	save()
	view := cache.Load(t.Context(), volumes)[v.Root()]
	if !view.Cached || len(view.Children) != cacheRootEntries || !view.Limited ||
		view.Current.Bytes != fresh.Current.Bytes || view.ChildCount != fresh.ChildCount ||
		len(view.Previews) != 1 || len(view.Previews[0].Children) != cachePreviewEntries || !view.Previews[0].Limited {
		t.Fatal("cached entries or aggregates violated bounds")
	}
	// A persisted name is never used as a path or allowed to escape its parent.
	record := cacheRecord(v, fresh)
	record.Previews[0].Survey.Children[0].Name = "../escaped"
	bad, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append([]byte("{\"Version\":1,\"Mode\":\"logical\"}\n"), bad...), 0600); err != nil {
		t.Fatal(err)
	}
	if len(cache.Load(t.Context(), volumes)) != 0 {
		t.Fatal("accepted a path from a corrupt cache entry")
	}
	save()
	if err := os.Remove(filepath.Join(child, "child-000")); err != nil {
		t.Fatal(err)
	}
	if len(cache.Load(t.Context(), volumes)) != 0 {
		t.Fatal("loaded cached aggregates with a missing preview entry")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(cache.Load(t.Context(), volumes)) != 0 {
		t.Fatal("loaded a damaged header")
	}
}
