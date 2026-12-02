//go:build linux && (amd64 || arm64)

package backend

import (
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const (
	sysOpenat2        = 437 // Linux UAPI on amd64 and arm64.
	atFDCWD           = -100
	oPath             = 0x200000
	resolveNoXDev     = 0x01
	resolveNoSymlinks = 0x04
)

type openHow struct{ flags, mode, resolve uint64 }

func linuxOpen(dirfd int, name string, flags, resolve uint64) (int, error) {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return -1, err
	}
	how := openHow{flags: flags | syscall.O_CLOEXEC, resolve: resolve}
	fd, _, errno := syscall.Syscall6(sysOpenat2, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how), 0, 0)
	if errno == syscall.ENOSYS {
		return -1, fmt.Errorf("safe filesystem traversal requires Linux 5.6+ with openat2 enabled: %w", errno)
	}
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

func readEntries(dir *os.File) ([]entry, error) {
	// Readdirnames avoids implicit stat calls on entries with unknown d_type.
	// All child metadata is queried with the mount restrictions in inspect.
	names, err := dir.Readdirnames(directoryBatch)
	entries := make([]entry, len(names))
	for i, name := range names {
		entries[i] = entry{name: name, kind: Unknown}
	}
	return entries, err
}

type fileInspector struct{}

func (*fileInspector) inspect(parent *os.File, name string, _ bool, mode SizeMode, timestamps bool) (entryInfo, *os.File, error) {
	info := entryInfo{kind: Unknown}
	fd, err := linuxOpen(int(parent.Fd()), name, oPath|syscall.O_NOFOLLOW, resolveNoXDev|resolveNoSymlinks)
	runtime.KeepAlive(parent)
	if errors.Is(err, syscall.EXDEV) {
		return info, nil, errBoundary
	}
	if err != nil {
		return info, nil, err
	}
	defer syscall.Close(fd)
	var stat syscall.Stat_t
	if err := syscall.Fstat(fd, &stat); err != nil {
		return info, nil, err
	}
	if timestamps {
		info.modified = time.Unix(stat.Mtim.Sec, stat.Mtim.Nsec)
	}
	switch stat.Mode & syscall.S_IFMT {
	case syscall.S_IFDIR:
		info.kind = Directory
		dir, err := openDirectory(fd, name)
		return info, dir, err
	case syscall.S_IFLNK:
		info.kind = Link
	case syscall.S_IFREG:
		info.kind = File
		info.links = uint64(stat.Nlink)
		info.id = fileID{device: uint64(stat.Dev), low: uint64(stat.Ino)}
		if mode == Logical && stat.Size >= 0 {
			info.bytes = uint64(stat.Size)
		} else if mode == Allocated && stat.Blocks >= 0 && uint64(stat.Blocks) <= math.MaxUint64/512 {
			info.bytes = uint64(stat.Blocks) * 512
		} else {
			return info, nil, errors.New("file size unavailable")
		}
	default:
		info.kind = Special
	}
	return info, nil, nil
}

func openDirectory(fd int, name string) (*os.File, error) {
	child, err := linuxOpen(fd, ".", syscall.O_RDONLY|syscall.O_DIRECTORY, resolveNoXDev|resolveNoSymlinks)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(child), name), nil
}

func directoryTimes(dir *os.File) (time.Time, time.Time, error) {
	info, err := dir.Stat()
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return time.Time{}, info.ModTime(), nil
}

func openRoot(v Volume) (*os.File, error) {
	fd, err := openMount(v)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)
	return openDirectory(fd, v.root)
}
