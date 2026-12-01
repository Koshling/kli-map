package backend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSymlinkIsNotTraversed(t *testing.T) {
	v := testVolume(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "elsewhere"), "outside the scan")
	if err := os.Symlink(outside, filepath.Join(v.root, "link")); err != nil {
		t.Fatal(err)
	}
	s := Scan(t.Context(), v, v.Root(), Logical, nil)
	if s.Current.State != Complete || s.Current.Bytes != 0 || len(s.Children) != 1 || s.Children[0].Kind != Link || s.Children[0].State != Excluded {
		t.Fatalf("symbolic link scan = %+v", s)
	}
	s = Scan(t.Context(), v, s.Children[0].ID, Logical, nil)
	if s.Current.State != Unavailable || s.Visited != 0 {
		t.Fatalf("explicit link target = %+v", s)
	}
}

func TestParseMountinfoAndRejectRemoteAncestors(t *testing.T) {
	const table = "10 0 8:1 / / rw - ext4 /dev/sda1 rw\n" +
		"11 10 8:1 /a\\040b /alias\\134folder rw - ext4 /dev/sda1 rw\n" +
		"12 10 0:42 / /remote rw - nfs server:/data rw\n" +
		"13 12 8:2 / /remote/local rw - xfs /dev/sdb rw\n"
	m, err := readMounts(strings.NewReader(table))
	if err != nil || len(m) != 4 {
		t.Fatalf("mounts = %+v, %v", m, err)
	}
	if m[1].root != "/a b" || m[1].path != "/alias\\folder" || volumeKey(m[0]) != volumeKey(m[1]) {
		t.Fatalf("mount alias = %+v", m[1])
	}
	byID := map[int]mountInfo{10: m[0], 11: m[1], 12: m[2], 13: m[3]}
	if localFilesystem(m[2].filesystem) || safeMountAncestors(m[3], byID) || !safeMountAncestors(m[1], byID) {
		t.Fatalf("incorrect mount ancestor classification: %+v", m)
	}
}
