package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func loadCache(ctx context.Context, cache SurveyCache, volumes []Volume) map[ID]Snapshot {
	views := make(map[ID]Snapshot)
	cache.Load(ctx, volumes, func(view Snapshot) bool {
		views[view.Current.ID] = view
		return true
	})
	return views
}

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
			if err := cache.Save(t.Context(), volumes, map[ID]Snapshot{v.Root(): original}); err != nil {
				t.Fatal(err)
			}
			// Live free space can change without rejecting the estimate.
			live := v
			live.Space.Free++
			got := loadCache(t.Context(), cache, []Volume{live})[v.Root()]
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
			if len(loadCache(t.Context(), cache, []Volume{changed})) != 0 ||
				len(loadCache(t.Context(), cache, nil)) != 0 || len(loadCache(t.Context(), wrong, volumes)) != 0 {
				t.Fatal("loaded a missing or changed volume, or the wrong measurement mode")
			}
			canceled, cancel := context.WithCancel(t.Context())
			cancel()
			if len(loadCache(canceled, cache, volumes)) != 0 {
				t.Fatal("loaded a canceled cache request")
			}
			if err := cache.Save(t.Context(), volumes, nil); err != nil {
				t.Fatal(err)
			}
			if len(loadCache(t.Context(), cache, volumes)) != 0 {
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
		if err := cache.Save(t.Context(), volumes, map[ID]Snapshot{v.Root(): fresh}); err != nil {
			t.Fatal(err)
		}
	}
	save()
	view := loadCache(t.Context(), cache, volumes)[v.Root()]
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
	if len(loadCache(t.Context(), cache, volumes)) != 0 {
		t.Fatal("accepted a path from a corrupt cache entry")
	}
	save()
	if err := os.Remove(filepath.Join(child, "child-000")); err != nil {
		t.Fatal(err)
	}
	filtered := loadCache(t.Context(), cache, volumes)[v.Root()]
	if !filtered.Cached || filtered.Current.State != Partial || filtered.Current.Bytes != fresh.Current.Bytes-1 ||
		len(filtered.Previews) != 1 || filtered.Previews[0].Current.Bytes != view.Previews[0].Current.Bytes-1 ||
		filtered.Previews[0].UnavailableChildren != 1 || filtered.Previews[0].ChildCount != view.Previews[0].ChildCount {
		t.Fatal("missing preview entry was not removed from both aggregates")
	}
	if _, ok := childrenByName(filtered.Previews[0])["child-000"]; ok {
		t.Fatal("missing entry survived in the preview")
	}
	if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if len(loadCache(t.Context(), cache, volumes)) != 0 {
		t.Fatal("loaded a damaged header")
	}
}

func TestSurveyCacheExcludesChangedChildrenAndPreviewOnlyDirectory(t *testing.T) {
	v := testVolume(t)
	for _, name := range []string{"changed", "preview", "keep"} {
		path := filepath.Join(v.root, name)
		mkdir(t, path)
		write(t, filepath.Join(path, "data"), name)
	}
	cache := SurveyCache{file: filepath.Join(t.TempDir(), "survey.jsonl"), mode: Logical}
	volumes := []Volume{v}
	if len(loadCache(t.Context(), cache, volumes)) != 0 {
		t.Fatal("found a cache before the first save")
	}
	fresh := ScanAtlas(t.Context(), v, v.Root(), Logical, nil)
	// A ranked directory preview can survive independently of root children.
	fresh.Children = fresh.Children[:2]
	fresh.Limited = true
	if err := cache.Save(t.Context(), volumes, map[ID]Snapshot{v.Root(): fresh}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"changed", "preview"} {
		dir := filepath.Join(v.root, name)
		for _, path := range []string{filepath.Join(dir, "data"), dir} {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(t, filepath.Join(v.root, "changed"), "replacement")
	got := loadCache(t.Context(), cache, volumes)[v.Root()]
	if !got.Cached || !got.Limited || got.Current.State != Partial || got.Current.Bytes != 4 ||
		got.ChildCount != 3 || got.UnavailableChildren != 2 || len(got.Children) != 1 ||
		got.Children[0].Name != "keep" || len(got.Previews) != 1 || got.Previews[0].Current.Name != "keep" {
		t.Fatalf("incorrect remaining cache: %+v", got)
	}
	refreshed := ScanAtlas(t.Context(), v, v.Root(), Logical, nil)
	if refreshed.Cached || refreshed.Current.State != Complete || refreshed.Current.Bytes != 15 {
		t.Fatalf("fresh survey did not recover: %+v", refreshed)
	}
}

func TestSurveyCacheCanceledOrBlockedSaveKeepsOldFile(t *testing.T) {
	v := testVolume(t)
	cache := SurveyCache{file: filepath.Join(t.TempDir(), "survey.jsonl"), mode: Logical}
	volumes := []Volume{v}
	fresh := ScanAtlas(t.Context(), v, v.Root(), Logical, nil)
	if err := cache.Save(t.Context(), volumes, map[ID]Snapshot{v.Root(): fresh}); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := cache.Save(canceled, volumes, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled save returned %v", err)
	}
	blocked := SurveyCache{file: filepath.Join(cache.file, "survey.jsonl"), mode: Logical}
	if err := blocked.Save(t.Context(), volumes, nil); err == nil {
		t.Fatal("wrote a cache where the parent is not a directory")
	}
	if len(loadCache(t.Context(), cache, volumes)) != 1 {
		t.Fatal("failed save replaced the last usable cache")
	}
}
