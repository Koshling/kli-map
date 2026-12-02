//go:build linux && (amd64 || arm64)

package backend

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

type mountInfo struct {
	id, parent         int
	device, root, path string
	filesystem, source string
	options            string
}

var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func readMounts(r io.Reader) ([]mountInfo, error) {
	var mounts []mountInfo
	scan := bufio.NewScanner(r)
	scan.Buffer(make([]byte, 4096), 1024*1024)
	for scan.Scan() {
		before, after, ok := strings.Cut(scan.Text(), " - ")
		fields, fs := strings.Fields(before), strings.Fields(after)
		if !ok || len(fields) < 6 || len(fs) < 3 {
			return nil, errors.New("invalid Linux mountinfo record")
		}
		id, e1 := strconv.Atoi(fields[0])
		parent, e2 := strconv.Atoi(fields[1])
		if e1 != nil || e2 != nil {
			return nil, errors.New("invalid Linux mount ID")
		}
		mounts = append(mounts, mountInfo{
			id: id, parent: parent, device: fields[2], root: mountEscapes.Replace(fields[3]),
			path: mountEscapes.Replace(fields[4]), filesystem: fs[0], source: mountEscapes.Replace(fs[1]),
			options: fields[5] + " " + fs[2],
		})
	}
	return mounts, scan.Err()
}

// Use a local filesystem list. Some network and userspace drivers use sources
// which look like local paths, so the source string alone is insufficient.
func localFilesystem(name string) bool {
	switch name {
	case "ext2", "ext3", "ext4", "xfs", "btrfs", "bcachefs", "f2fs", "zfs",
		"jfs", "reiserfs", "nilfs2", "vfat", "msdos", "exfat", "ntfs", "ntfs3",
		"iso9660", "udf", "hfs", "hfsplus", "erofs", "squashfs", "ubifs":
		return true
	}
	return false
}

func safeMountAncestors(m mountInfo, byID map[int]mountInfo) bool {
	for steps := 0; steps <= len(byID); steps++ {
		parent, ok := byID[m.parent]
		if !ok || parent.id == m.id {
			return true
		}
		if !localFilesystem(parent.filesystem) {
			switch parent.filesystem {
			case "rootfs", "overlay", "tmpfs", "ramfs":
				// These may contain local mounts, but are never scanned themselves.
			default:
				return false
			}
		}
		m = parent
	}
	return false
}

func volumeKey(m mountInfo) string {
	// Btrfs mounts of the same volume may report different st_dev values.
	if m.filesystem == "btrfs" && strings.HasPrefix(m.source, "/dev/") {
		return m.filesystem + ":" + m.source
	}
	return m.filesystem + ":" + m.device + ":" + m.source
}

func DefaultSizeMode() SizeMode { return Allocated }

func Volumes(ctx context.Context) ([]Volume, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	mounts, err := readMounts(f)
	f.Close()
	if err != nil {
		return nil, err
	}
	byID := make(map[int]mountInfo, len(mounts))
	for _, m := range mounts {
		byID[m.id] = m
	}
	groups := make(map[string][]mountInfo)
	for _, m := range mounts {
		if localFilesystem(m.filesystem) && safeMountAncestors(m, byID) {
			key := volumeKey(m)
			groups[key] = append(groups[key], m)
		}
	}
	volumes := make([]Volume, 0, len(groups))
	for key, group := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Prefer a mount exposing more of the filesystem ("/" before a bind
		// subtree). Display all aliases, but scan through one root only.
		sort.Slice(group, func(i, j int) bool {
			a, b := group[i], group[j]
			if len(a.root) != len(b.root) {
				return len(a.root) < len(b.root)
			}
			if len(a.path) != len(b.path) {
				return len(a.path) < len(b.path)
			}
			return a.path < b.path
		})
		first := group[0]
		v := Volume{ID: key, Name: first.path, Filesystem: first.filesystem, root: first.path, mountID: first.id,
			mountParameters: first.device + "\x00" + first.root + "\x00" + first.options}
		v.Removable = removableBlockDevice(first.device, first.filesystem)
		for _, m := range group {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			v.Mounts = append(v.Mounts, m.path)
			if v.Space.Known {
				continue
			}
			candidate := Volume{root: m.path, mountID: m.id}
			v.Space, err = linuxCapacity(candidate)
			if err != nil {
				v.spaceIssue = err.Error()
				continue
			}
			v.Name, v.root, v.mountID, v.spaceIssue = m.path, m.path, m.id, ""
			v.mountParameters = m.device + "\x00" + m.root + "\x00" + m.options
		}
		slices.Sort(v.Mounts)
		v.Mounts = slices.Compact(v.Mounts)
		volumes = append(volumes, v)
	}
	sort.Slice(volumes, func(i, j int) bool {
		if volumes[i].Name == volumes[j].Name {
			return volumes[i].ID < volumes[j].ID
		}
		return volumes[i].Name < volumes[j].Name
	})
	return volumes, nil
}

func removableBlockDevice(device, fs string) bool {
	if fs == "iso9660" || fs == "udf" {
		return true
	}
	path, err := filepath.EvalSymlinks(filepath.Join("/sys/dev/block", device))
	if err != nil || !strings.HasPrefix(path, "/sys/devices/") {
		return false
	}
	for _, p := range []string{path, filepath.Dir(path)} {
		if data, err := os.ReadFile(filepath.Join(p, "removable")); err == nil && strings.TrimSpace(string(data)) == "1" {
			return true
		}
	}
	return false
}

func openMount(v Volume) (int, error) {
	fd, err := linuxOpen(atFDCWD, v.root, oPath|syscall.O_DIRECTORY, resolveNoSymlinks)
	if err != nil || v.mountID == 0 {
		return fd, err
	}
	data, err := os.ReadFile("/proc/self/fdinfo/" + strconv.Itoa(fd))
	if err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			value, ok := strings.CutPrefix(line, "mnt_id:")
			if ok && strings.TrimSpace(value) == strconv.Itoa(v.mountID) {
				return fd, nil
			}
		}
		err = errors.New("mount changed or is hidden")
	}
	syscall.Close(fd)
	return -1, err
}

func linuxCapacity(v Volume) (Capacity, error) {
	fd, err := openMount(v)
	if err != nil {
		return Capacity{}, err
	}
	defer syscall.Close(fd)
	var st syscall.Statfs_t
	if err := syscall.Fstatfs(fd, &st); err != nil {
		return Capacity{}, err
	}
	unit := st.Frsize
	if unit == 0 {
		unit = st.Bsize
	}
	if unit <= 0 || max(st.Blocks, st.Bfree, st.Bavail) > math.MaxUint64/uint64(unit) {
		return Capacity{}, fmt.Errorf("invalid filesystem capacity")
	}
	return Capacity{Known: true, Total: st.Blocks * uint64(unit), Free: st.Bfree * uint64(unit), Available: st.Bavail * uint64(unit)}, nil
}
