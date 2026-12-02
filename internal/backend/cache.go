package backend

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	surveyCacheVersion  = 1
	cacheRootEntries    = 128
	cachePreviewEntries = 64
	// Budget roughly 300 bytes for each of the 896 possible names and
	// aggregates per volume, with room for at least 16 full records.
	cacheRecordBytes = 256 << 10
	cacheFileBytes   = 16 * cacheRecordBytes
)

type SurveyCache struct {
	file string
	mode SizeMode
}

func OpenSurveyCache(mode SizeMode) (SurveyCache, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return SurveyCache{}, err
	}
	return SurveyCache{file: filepath.Join(dir, "kli-map", "survey-"+string(mode)+".jsonl"), mode: mode}, nil
}

type cacheHeader struct {
	Version int
	Mode    SizeMode
}

type cachedVolume struct {
	ID, Mount string
	At        time.Time
	Visited   uint64
	Issues    uint64
	Root      cachedSurvey
	Previews  []cachedPreview `json:",omitempty"`
}

type cachedPreview struct {
	Directory cachedTerritory
	Survey    cachedSurvey
}

type cachedSurvey struct {
	Bytes              uint64
	State              State
	Count, Unavailable int
	Children           []cachedTerritory `json:",omitempty"`
}

type cachedTerritory struct {
	Name   string
	Bytes  uint64
	Kind   Kind
	State  State
	Shared bool `json:",omitempty"`
}

func (v Volume) cacheMount() string {
	h := sha256.New()
	// Linux IDs assigned by the kernel can change across boots. Compare
	// the device, mount root and options as well as today's visible paths.
	fmt.Fprintf(h, "%q %q %q %q %q %t %t", v.ID, v.root, v.Filesystem, v.mountParameters, v.Mounts, v.Removable, v.Space.Known)
	return fmt.Sprintf("%x", h.Sum(nil))
}

func cacheName(name string) bool {
	return name != "" && name != "." && name != ".." && utf8.ValidString(name) &&
		!strings.ContainsAny(name, "/\x00")
}

func (c cachedTerritory) valid() bool {
	return cacheName(c.Name) && (c.Kind == Directory || c.Kind == File) &&
		(c.State == Complete || c.State == Partial)
}

func cacheTerritory(node Territory) cachedTerritory {
	return cachedTerritory{node.Name, node.Bytes, node.Kind, node.State, node.Shared}
}

func packSurvey(view Snapshot, limit int) cachedSurvey {
	s := cachedSurvey{Bytes: view.Current.Bytes, State: view.Current.State, Count: view.ChildCount,
		Unavailable: view.UnavailableChildren}
	children := slices.DeleteFunc(slices.Clone(view.Children), func(t Territory) bool {
		return !cacheTerritory(t).valid()
	})
	slices.SortFunc(children, rank)
	for _, child := range children[:min(len(children), limit)] {
		s.Children = append(s.Children, cacheTerritory(child))
	}
	return s
}

func cacheRecord(v Volume, view Snapshot) cachedVolume {
	record := cachedVolume{ID: v.ID, Mount: v.cacheMount(), At: view.SurveyedAt,
		Visited: view.Visited, Issues: view.Issues, Root: packSurvey(view, cacheRootEntries)}
	for _, preview := range view.Previews[:min(len(view.Previews), previewDirectories)] {
		if dir := cacheTerritory(preview.Current); dir.valid() && dir.Kind == Directory {
			record.Previews = append(record.Previews, cachedPreview{dir, packSurvey(preview, cachePreviewEntries)})
		}
	}
	return record
}

func (c cachedTerritory) territory(parent ID) Territory {
	return Territory{ID: parent.child(c.Name), Parent: parent, Name: c.Name, Bytes: c.Bytes, Kind: c.Kind, State: c.State, Shared: c.Shared}
}

func (s cachedSurvey) snapshot(ctx context.Context, parent Territory, mode SizeMode, at time.Time, limit int, check func(cachedTerritory) (Territory, bool)) (Snapshot, bool) {
	if s.State != parent.State || s.Bytes != parent.Bytes || s.Count < len(s.Children) ||
		s.Unavailable < 0 || s.Unavailable > s.Count-len(s.Children) || len(s.Children) > limit {
		return Snapshot{}, false
	}
	view := Snapshot{Current: parent, SurveyedAt: at, Mode: mode, Cached: true,
		ChildCount: s.Count, UnavailableChildren: s.Unavailable, Limited: s.Count > len(s.Children)}
	seen := make(map[string]bool, len(s.Children))
	remaining := s.Bytes
	for _, item := range s.Children {
		if ctx.Err() != nil || !item.valid() || seen[item.Name] || item.Bytes > remaining {
			return Snapshot{}, false
		}
		seen[item.Name] = true
		remaining -= item.Bytes
		if node, ok := check(item); ok {
			view.Current.Bytes -= item.Bytes - node.Bytes
			if node.State == Partial {
				view.Current.State = Partial
			}
			view.Children = append(view.Children, node)
		} else {
			excludeCachedChild(&view, item.Bytes)
		}
	}
	orderChildren(view.Children)
	return view, true
}

func excludeCachedChild(view *Snapshot, bytes uint64) {
	view.Current.Bytes -= bytes
	view.Current.State = Partial
	view.UnavailableChildren++
	view.Limited = true
}

func (s cachedSurvey) checkChildren(ctx context.Context, parent Territory, dir *os.File, mode SizeMode, at time.Time, files *fileInspector) (Snapshot, bool) {
	return s.snapshot(ctx, parent, mode, at, cachePreviewEntries, func(item cachedTerritory) (Territory, bool) {
		return item.territory(parent.ID), cachedChildExists(files, dir, item)
	})
}

func cachedChildExists(files *fileInspector, dir *os.File, item cachedTerritory) bool {
	info, child, err := files.inspect(dir, item.Name, item.Kind == Directory, Logical, false)
	if child != nil {
		child.Close()
	}
	return err == nil && info.kind == item.Kind && (item.Kind != Directory || child != nil)
}

func (r cachedVolume) snapshot(ctx context.Context, v Volume, mode SizeMode) (Snapshot, bool) {
	if r.Mount != v.cacheMount() || r.At.IsZero() || len(r.Previews) > previewDirectories ||
		len(r.Root.Children) > cacheRootEntries || (r.Root.State != Complete && r.Root.State != Partial) {
		return Snapshot{}, false
	}
	dir, err := openTarget(ctx, v, v.Root())
	if err != nil {
		return Snapshot{}, false
	}
	defer dir.Close()

	root := v.territory(v.Root())
	root.State, root.Bytes = r.Root.State, r.Root.Bytes
	var files fileInspector
	roots := make(map[string]cachedTerritory, len(r.Root.Children))
	remaining := root.Bytes
	for _, child := range r.Root.Children {
		if child.Bytes > remaining {
			return Snapshot{}, false
		}
		roots[child.Name] = child
		remaining -= child.Bytes
	}
	// A directory retained in both lists needs only one access check. The
	// root uses the resulting summary's contribution after exclusions.
	checked := make(map[string]Territory, len(r.Previews))
	var previews []Snapshot
	var excludedBytes uint64
	var excludedCount, previewOnly int
	for _, preview := range r.Previews {
		item := preview.Directory
		_, seen := checked[item.Name]
		if ctx.Err() != nil || !item.valid() || item.Kind != Directory || seen {
			return Snapshot{}, false
		}
		saved, inRoot := roots[item.Name]
		if inRoot {
			if saved != item {
				return Snapshot{}, false
			}
		} else {
			if item.Bytes > remaining {
				return Snapshot{}, false
			}
			remaining -= item.Bytes
			previewOnly++
		}
		info, child, err := files.inspect(dir, item.Name, true, Logical, false)
		checked[item.Name] = Territory{}
		if err != nil || info.kind != Directory || child == nil {
			if child != nil {
				child.Close()
			}
			if !inRoot {
				excludedBytes += item.Bytes
				excludedCount++
			}
			continue
		}
		sub, ok := preview.Survey.checkChildren(ctx, item.territory(root.ID), child, mode, r.At, &files)
		child.Close()
		if !ok {
			return Snapshot{}, false
		}
		previews = append(previews, sub)
		checked[item.Name] = sub.Current
		if !inRoot {
			excludedBytes += item.Bytes - sub.Current.Bytes
		}
	}
	view, ok := r.Root.snapshot(ctx, root, mode, r.At, cacheRootEntries, func(item cachedTerritory) (Territory, bool) {
		if node, checked := checked[item.Name]; checked {
			return node, node.ID != (ID{})
		}
		return item.territory(root.ID), cachedChildExists(&files, dir, item)
	})
	if !ok || ctx.Err() != nil || previewOnly > r.Root.Count-r.Root.Unavailable-len(r.Root.Children) {
		return Snapshot{}, false
	}
	view.Visited, view.Issues, view.Previews = r.Visited, r.Issues, previews
	view.Current.Bytes -= excludedBytes
	view.UnavailableChildren += excludedCount
	for _, sub := range previews {
		if sub.Current.State == Partial {
			view.Current.State = Partial
		}
	}
	if excludedCount > 0 {
		view.Current.State = Partial
	}
	return view, true
}

// Load restores estimates for today's volumes after checking cached names
// through the same metadata-only, no-follow traversal used by a survey.
func (c SurveyCache) Load(ctx context.Context, volumes []Volume, yield func(Snapshot) bool) {
	if ctx.Err() != nil {
		return
	}
	stat, err := os.Lstat(c.file)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > cacheFileBytes {
		return
	}
	file, err := os.Open(c.file)
	if err != nil {
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(io.LimitReader(file, cacheFileBytes))
	scanner.Buffer(make([]byte, 4096), cacheRecordBytes)
	var header cacheHeader
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &header) != nil ||
		header.Version != surveyCacheVersion || header.Mode != c.mode {
		return
	}
	current := make(map[string]Volume, len(volumes))
	for _, v := range volumes {
		current[v.ID] = v
	}
	for ctx.Err() == nil && scanner.Scan() {
		var record cachedVolume
		if json.Unmarshal(scanner.Bytes(), &record) == nil {
			if v, ok := current[record.ID]; ok {
				delete(current, record.ID)
				if view, ok := record.snapshot(ctx, v, c.mode); ok && !yield(view) {
					return
				}
			}
		}
	}
}

// Save writes a private, versioned cache beside the previous file and
// replaces it only after the new data has been written and synced.
func (c SurveyCache) Save(ctx context.Context, volumes []Volume, views map[ID]Snapshot) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Dir(c.file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".survey-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = c.write(ctx, temp, volumes, views)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = temp.Sync()
	}
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), c.file)
}

func (c SurveyCache) write(ctx context.Context, file *os.File, volumes []Volume, views map[ID]Snapshot) error {
	out := bufio.NewWriter(file)
	if err := json.NewEncoder(out).Encode(cacheHeader{surveyCacheVersion, c.mode}); err != nil {
		return err
	}
	written := out.Buffered()
	for _, v := range volumes {
		if err := ctx.Err(); err != nil {
			return err
		}
		view, ok := views[v.Root()]
		if !ok || view.Synthetic || view.Mode != c.mode || view.SurveyedAt.IsZero() || view.Current.ID != v.Root() ||
			(view.Current.State != Complete && view.Current.State != Partial) {
			continue
		}
		data, err := json.Marshal(cacheRecord(v, view))
		if err != nil {
			return err
		}
		if len(data)+1 >= cacheRecordBytes || written+len(data)+1 > cacheFileBytes {
			continue
		}
		if _, err := out.Write(data); err != nil {
			return err
		}
		if err := out.WriteByte('\n'); err != nil {
			return err
		}
		written += len(data) + 1
	}
	return out.Flush()
}
