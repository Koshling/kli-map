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

func (s cachedSurvey) snapshot(ctx context.Context, parent Territory, dir *os.File, mode SizeMode, at time.Time, limit int, files *fileInspector) (Snapshot, bool) {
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
		info, child, err := files.inspect(dir, item.Name, item.Kind == Directory, Logical, false)
		if child != nil {
			child.Close()
		}
		if err != nil || info.kind != item.Kind {
			return Snapshot{}, false
		}
		view.Children = append(view.Children, item.territory(parent.ID))
	}
	orderChildren(view.Children)
	return view, true
}

func (r cachedVolume) snapshot(ctx context.Context, v Volume, mode SizeMode) (Snapshot, bool) {
	if r.Mount != v.cacheMount() || r.At.IsZero() || len(r.Previews) > previewDirectories ||
		(r.Root.State != Complete && r.Root.State != Partial) {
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
	view, ok := r.Root.snapshot(ctx, root, dir, mode, r.At, cacheRootEntries, &files)
	if !ok {
		return Snapshot{}, false
	}
	view.Visited, view.Issues = r.Visited, r.Issues
	seen := make(map[string]bool, len(r.Previews))
	roots := make(map[string]Territory, len(view.Children))
	remaining := root.Bytes
	for _, child := range view.Children {
		roots[child.Name] = child
		remaining -= child.Bytes
	}
	for _, preview := range r.Previews {
		item := preview.Directory
		if ctx.Err() != nil || !item.valid() || item.Kind != Directory || seen[item.Name] || item.Bytes > root.Bytes {
			return Snapshot{}, false
		}
		seen[item.Name] = true
		parent := item.territory(root.ID)
		if child, ok := roots[item.Name]; ok {
			if child != parent {
				return Snapshot{}, false
			}
		} else {
			if item.Bytes > remaining {
				return Snapshot{}, false
			}
			remaining -= item.Bytes
		}
		info, child, err := files.inspect(dir, item.Name, true, Logical, false)
		if err != nil || info.kind != Directory || child == nil {
			return Snapshot{}, false
		}
		sub, ok := preview.Survey.snapshot(ctx, parent, child, mode, r.At, cachePreviewEntries, &files)
		child.Close()
		if !ok {
			return Snapshot{}, false
		}
		view.Previews = append(view.Previews, sub)
	}
	return view, true
}

// Load restores estimates for today's volumes after checking cached names
// through the same metadata-only, no-follow traversal used by a survey.
func (c SurveyCache) Load(ctx context.Context, volumes []Volume) map[ID]Snapshot {
	if ctx.Err() != nil {
		return nil
	}
	stat, err := os.Lstat(c.file)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > cacheFileBytes {
		return nil
	}
	file, err := os.Open(c.file)
	if err != nil {
		return nil
	}
	defer file.Close()

	scanner := bufio.NewScanner(io.LimitReader(file, cacheFileBytes))
	scanner.Buffer(make([]byte, 4096), cacheRecordBytes)
	var header cacheHeader
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &header) != nil ||
		header.Version != surveyCacheVersion || header.Mode != c.mode {
		return nil
	}
	current := make(map[string]Volume, len(volumes))
	for _, v := range volumes {
		current[v.ID] = v
	}
	views := make(map[ID]Snapshot)
	for ctx.Err() == nil && scanner.Scan() {
		var record cachedVolume
		if json.Unmarshal(scanner.Bytes(), &record) == nil {
			if v, ok := current[record.ID]; ok {
				delete(current, record.ID)
				if view, ok := record.snapshot(ctx, v, c.mode); ok {
					views[v.Root()] = view
				}
			}
		}
	}
	return views
}

// Save writes a private, versioned cache beside the previous file and
// replaces it only after the new data has been written and synced.
func (c SurveyCache) Save(volumes []Volume, views map[ID]Snapshot) error {
	dir := filepath.Dir(c.file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".survey-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = c.write(temp, volumes, views)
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
	return os.Rename(temp.Name(), c.file)
}

func (c SurveyCache) write(file *os.File, volumes []Volume, views map[ID]Snapshot) error {
	out := bufio.NewWriter(file)
	if err := json.NewEncoder(out).Encode(cacheHeader{surveyCacheVersion, c.mode}); err != nil {
		return err
	}
	written := out.Buffered()
	for _, v := range volumes {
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
