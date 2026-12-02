package backend

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var ntdll = syscall.NewLazyDLL("ntdll.dll")
var ntCreateFile = ntdll.NewProc("NtCreateFile")
var ntQueryInformationFile = ntdll.NewProc("NtQueryInformationFile")
var ntStatusToWin32 = ntdll.NewProc("RtlNtStatusToDosError")
var fileInfoEx = kernel32.NewProc("GetFileInformationByHandleEx")

const (
	readAttributes         = 0x80
	listDirectory          = 0x01
	synchronize            = 0x00100000
	shareAll               = syscall.FILE_SHARE_READ | syscall.FILE_SHARE_WRITE | syscall.FILE_SHARE_DELETE
	fileOpen               = 1
	fileDirectory          = 0x01
	fileSyncNonalert       = 0x20
	fileNonDirectory       = 0x40
	openReparsePoint       = 0x00200000
	objDontReparse         = 0x1000
	statusReparse          = 0xc000050b
	fileStatInformation    = 68
	statusNotImplemented   = 0xc0000002
	statusInvalidInfoClass = 0xc0000003
	statusNotSupported     = 0xc00000bb
)

type unicodeString struct {
	length, maximum uint16
	buffer          *uint16
}

type objectAttributes struct {
	length        uint32
	root          syscall.Handle
	name          *unicodeString
	flags         uint32
	security, qos uintptr
}

type ioStatusBlock struct {
	status, information uintptr
}

type fileStandardInfo struct {
	allocation, endOfFile int64
	links                 uint32
	deletePending         byte
	directory             byte
}

// FILE_STAT_INFORMATION combines attributes, allocation and link count.
type fileStatInfo struct {
	id, created, accessed, modified, changed       int64
	allocation, endOfFile                          int64
	attributes, reparseTag, links, effectiveAccess uint32
}

type fileInspector struct {
	legacyAllocation bool
}

func (r *fileInspector) allocatedInfo(h syscall.Handle) (fileStatInfo, bool) {
	var data fileStatInfo
	if r.legacyAllocation {
		return data, false
	}
	var io ioStatusBlock
	status, _, _ := ntQueryInformationFile.Call(uintptr(h), uintptr(unsafe.Pointer(&io)), uintptr(unsafe.Pointer(&data)), unsafe.Sizeof(data), fileStatInformation)
	switch uint32(status) {
	case statusNotImplemented, statusInvalidInfoClass, statusNotSupported:
		// The entire traversal is restricted to this filesystem. Avoid
		// repeating a query rejected by the OS or filesystem driver.
		r.legacyAllocation = true
	case 0:
		if io.information == unsafe.Sizeof(data) && data.attributes != 0 && data.links != 0 && data.allocation >= 0 {
			return data, true
		}
	}
	return data, false
}

func readEntries(dir *os.File) ([]entry, error) {
	list, err := dir.ReadDir(directoryBatch)
	entries := make([]entry, len(list))
	for i, e := range list {
		kind := Special
		info, _ := e.Info() // Windows ReadDir obtains attributes in the enumeration.
		var attr *syscall.Win32FileAttributeData
		if info != nil {
			attr, _ = info.Sys().(*syscall.Win32FileAttributeData)
		}
		switch {
		case e.Type()&os.ModeSymlink != 0 || attr != nil && attr.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0:
			kind = Link
		case e.IsDir():
			kind = Directory
		case e.Type().IsRegular():
			kind = File
		}
		entries[i] = entry{e.Name(), kind}
	}
	return entries, err
}

func openWindowsChild(parent *os.File, name string, directory bool) (syscall.Handle, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `\/:`) {
		return 0, errors.New("invalid Windows path component")
	}
	nameUTF16, err := syscall.UTF16FromString(name)
	if err != nil {
		return 0, err
	}
	bytes := len(nameUTF16) * 2
	if bytes > 65535 {
		return 0, errors.New("Windows path component too long")
	}
	ntName := unicodeString{uint16(bytes - 2), uint16(bytes), &nameUTF16[0]}
	attrs := objectAttributes{root: syscall.Handle(parent.Fd()), name: &ntName, flags: objDontReparse}
	attrs.length = uint32(unsafe.Sizeof(attrs))
	access, options := uintptr(readAttributes|synchronize), uintptr(openReparsePoint|fileSyncNonalert|fileNonDirectory)
	if directory {
		access |= listDirectory
		options = openReparsePoint | fileSyncNonalert | fileDirectory
	}
	var handle syscall.Handle
	var statusBlock ioStatusBlock
	status, _, _ := ntCreateFile.Call(
		uintptr(unsafe.Pointer(&handle)), access, uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&statusBlock)), 0, 0, shareAll, fileOpen, options, 0, 0,
	)
	runtime.KeepAlive(parent)
	runtime.KeepAlive(&ntName)
	if uint32(status) == statusReparse {
		return 0, errBoundary
	}
	if int32(status) < 0 {
		code, _, _ := ntStatusToWin32.Call(uintptr(uint32(status)))
		return 0, syscall.Errno(code)
	}
	return handle, nil
}

func (r *fileInspector) inspect(parent *os.File, name string, directory bool, mode SizeMode, timestamps bool) (entryInfo, *os.File, error) {
	info := entryInfo{kind: File}
	if directory {
		info.kind = Directory
	}
	h, err := openWindowsChild(parent, name, directory)
	if err != nil {
		return info, nil, err
	}
	if !directory && mode == Allocated && !timestamps {
		if data, ok := r.allocatedInfo(h); ok {
			defer syscall.CloseHandle(h)
			if data.attributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
				info.kind = Link
				return info, nil, nil
			}
			info.bytes, info.links = uint64(data.allocation), uint64(data.links)
			err := loadLinkID(h, &info)
			return info, nil, err
		}
	}
	var base syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &base); err != nil {
		syscall.CloseHandle(h)
		return info, nil, err
	}
	if base.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		syscall.CloseHandle(h)
		info.kind = Link
		return info, nil, nil
	}
	if timestamps && (base.CreationTime.HighDateTime != 0 || base.CreationTime.LowDateTime != 0) {
		info.created = time.Unix(0, base.CreationTime.Nanoseconds())
	}
	if timestamps && (base.LastWriteTime.HighDateTime != 0 || base.LastWriteTime.LowDateTime != 0) {
		info.modified = time.Unix(0, base.LastWriteTime.Nanoseconds())
	}
	if directory {
		return info, os.NewFile(uintptr(h), name), nil
	}
	defer syscall.CloseHandle(h)
	info.links = uint64(base.NumberOfLinks)
	info.bytes = uint64(base.FileSizeHigh)<<32 | uint64(base.FileSizeLow)
	if mode == Allocated {
		var standard fileStandardInfo
		ok, _, err := fileInfoEx.Call(uintptr(h), 1, uintptr(unsafe.Pointer(&standard)), unsafe.Sizeof(standard))
		if ok == 0 {
			return info, nil, err
		}
		if standard.allocation < 0 {
			return info, nil, errors.New("file allocation size unavailable")
		}
		info.bytes = uint64(standard.allocation)
		info.links = uint64(standard.links)
	}
	err = loadLinkID(h, &info)
	return info, nil, err
}

func loadLinkID(h syscall.Handle, info *entryInfo) error {
	if info.links <= 1 {
		return nil
	}
	var id fileID // FILE_ID_INFO consists of a 64-bit volume ID and a 128-bit file ID.
	ok, _, err := fileInfoEx.Call(uintptr(h), 18, uintptr(unsafe.Pointer(&id)), unsafe.Sizeof(id))
	if ok == 0 {
		return fmt.Errorf("hard-link identity unavailable: %w", err)
	}
	info.id = id
	return nil
}

func openRoot(v Volume) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(v.root)
	if err != nil {
		return nil, err
	}
	h, err := syscall.CreateFile(name, listDirectory|readAttributes, shareAll, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		syscall.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 {
		syscall.CloseHandle(h)
		return nil, errors.New("volume root is not a plain directory")
	}
	return os.NewFile(uintptr(h), v.root), nil
}

func directoryTimes(dir *os.File) (created, modified time.Time, err error) {
	var info syscall.ByHandleFileInformation
	err = syscall.GetFileInformationByHandle(syscall.Handle(dir.Fd()), &info)
	if err != nil {
		return
	}
	if info.CreationTime.HighDateTime != 0 || info.CreationTime.LowDateTime != 0 {
		created = time.Unix(0, info.CreationTime.Nanoseconds())
	}
	if info.LastWriteTime.HighDateTime != 0 || info.LastWriteTime.LowDateTime != 0 {
		modified = time.Unix(0, info.LastWriteTime.Nanoseconds())
	}
	return
}
