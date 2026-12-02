package backend

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

var firstVolume = kernel32.NewProc("FindFirstVolumeW")
var nextVolume = kernel32.NewProc("FindNextVolumeW")
var closeVolume = kernel32.NewProc("FindVolumeClose")
var volumePaths = kernel32.NewProc("GetVolumePathNamesForVolumeNameW")
var volumeInfo = kernel32.NewProc("GetVolumeInformationW")
var driveType = kernel32.NewProc("GetDriveTypeW")
var diskSpace = kernel32.NewProc("GetDiskSpaceInformationW")
var diskSpaceEx = kernel32.NewProc("GetDiskFreeSpaceExW")

type diskSpaceInformation struct {
	total, free, poolUnavailable                    uint64
	callerTotal, callerFree, callerPoolUnavailable  uint64
	used, reserved, storageReserve, committed, pool uint64
	sectorsPerUnit, bytesPerSector                  uint32
}

func DefaultSizeMode() SizeMode { return Logical }

func Volumes(ctx context.Context) ([]Volume, error) {
	var name [1024]uint16
	h, _, err := firstVolume.Call(uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
	if syscall.Handle(h) == syscall.InvalidHandle {
		if errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
			return nil, nil
		}
		return nil, err
	}
	defer closeVolume.Call(h)
	var volumes []Volume
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if v, ok := windowsVolume(syscall.UTF16ToString(name[:])); ok {
			volumes = append(volumes, v)
		}
		ok, _, err := nextVolume.Call(h, uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)))
		if ok == 0 {
			if errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
				break
			}
			return volumes, err
		}
	}
	sort.Slice(volumes, func(i, j int) bool {
		if volumes[i].Name == volumes[j].Name {
			return volumes[i].ID < volumes[j].ID
		}
		return volumes[i].Name < volumes[j].Name
	})
	return volumes, nil
}

func windowsVolume(guid string) (Volume, bool) {
	root, err := syscall.UTF16FromString(guid)
	if err != nil {
		return Volume{}, false
	}
	k, _, _ := driveType.Call(uintptr(unsafe.Pointer(&root[0])))
	const driveRemovable, driveFixed, driveCDROM, driveRAMDisk = 2, 3, 5, 6
	if k != driveFixed && k != driveRemovable && k != driveCDROM && k != driveRAMDisk {
		return Volume{}, false
	}
	v := Volume{ID: strings.ToLower(guid), Name: guid, root: guid, Removable: k == driveRemovable || k == driveCDROM}
	v.Mounts, err = windowsMounts(root)
	if err != nil {
		v.spaceIssue = err.Error()
		return v, true
	}
	if len(v.Mounts) == 0 {
		return Volume{}, false
	}
	v.Name = v.Mounts[0]
	var label [261]uint16
	var fs [261]uint16
	var serial, flags uint32
	ok, _, _ := volumeInfo.Call(uintptr(unsafe.Pointer(&root[0])), uintptr(unsafe.Pointer(&label[0])), uintptr(len(label)),
		uintptr(unsafe.Pointer(&serial)), 0, uintptr(unsafe.Pointer(&flags)), uintptr(unsafe.Pointer(&fs[0])), uintptr(len(fs)))
	if ok != 0 {
		v.mountParameters = fmt.Sprintf("%08x:%08x", serial, flags)
		v.Filesystem = syscall.UTF16ToString(fs[:])
		if text := syscall.UTF16ToString(label[:]); text != "" {
			v.Name += " " + text
		}
	}
	v.Space, err = windowsCapacity(root)
	if err != nil {
		v.spaceIssue = err.Error()
	}
	return v, true
}

func windowsMounts(root []uint16) ([]string, error) {
	buffer := make([]uint16, 512)
	var needed uint32
	for {
		ok, _, err := volumePaths.Call(uintptr(unsafe.Pointer(&root[0])), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), uintptr(unsafe.Pointer(&needed)))
		if ok != 0 {
			break
		}
		if !errors.Is(err, syscall.ERROR_MORE_DATA) || uint64(needed) <= uint64(len(buffer)) || needed > 1<<20 {
			return nil, err
		}
		buffer = make([]uint16, needed)
	}
	var mounts []string
	for start, i := 0, 0; i < len(buffer); i++ {
		if buffer[i] != 0 {
			continue
		}
		if start == i {
			break
		}
		mounts = append(mounts, syscall.UTF16ToString(buffer[start:i]))
		start = i + 1
	}
	slices.Sort(mounts)
	return mounts, nil
}

func windowsCapacity(root []uint16) (Capacity, error) {
	if diskSpace.Find() == nil {
		var data diskSpaceInformation
		code, _, _ := diskSpace.Call(uintptr(unsafe.Pointer(&root[0])), uintptr(unsafe.Pointer(&data)))
		if code == 0 {
			unit := uint64(data.sectorsPerUnit) * uint64(data.bytesPerSector)
			if unit == 0 || max(data.total, data.free, data.callerFree) > math.MaxUint64/unit {
				return Capacity{}, fmt.Errorf("invalid volume capacity")
			}
			return Capacity{Known: true, Total: data.total * unit, Free: data.free * unit, Available: data.callerFree * unit}, nil
		}
	}
	var c Capacity
	ok, _, err := diskSpaceEx.Call(uintptr(unsafe.Pointer(&root[0])), uintptr(unsafe.Pointer(&c.Available)), uintptr(unsafe.Pointer(&c.Total)), uintptr(unsafe.Pointer(&c.Free)))
	if ok == 0 {
		return Capacity{}, err
	}
	c.Known, c.TotalMayReflectQuota = true, true
	return c, nil
}
