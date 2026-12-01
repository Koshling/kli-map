package backend

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWindowsScanThroughDiscoveredVolume(t *testing.T) {
	fixture := t.TempDir()
	write(t, filepath.Join(fixture, "data"), "12345")
	drive := filepath.VolumeName(fixture)
	if len(drive) != 2 || drive[1] != ':' {
		t.Skip("test fixture must be on a drive-letter mount")
	}
	volumes, err := Volumes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range volumes {
		for _, path := range v.Mounts {
			if !strings.EqualFold(path, drive+"\\") {
				continue
			}
			relative := filepath.ToSlash(strings.TrimLeft(fixture[len(drive):], "\\"))
			s := Scan(t.Context(), v, ID{Volume: v.ID, Path: relative}, Logical, nil)
			if s.Current.State != Complete || s.Current.Bytes != 5 || len(s.Children) != 1 {
				t.Fatalf("scan through discovered volume = %+v", s)
			}
			return
		}
	}
	t.Fatalf("test drive %s is missing from discovered local volumes", drive)
}

func TestJunctionIsNotTraversed(t *testing.T) {
	v := testVolume(t)
	outside := t.TempDir()
	write(t, filepath.Join(outside, "unrelated.dat"), "outside the scan")
	junction := filepath.Join(v.root, "junction")
	if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", junction, outside).CombinedOutput(); err != nil {
		t.Fatalf("create test junction: %v (%s)", err, out)
	}
	t.Cleanup(func() {
		if err := os.Remove(junction); err != nil {
			t.Error(err)
		}
	})
	s := Scan(t.Context(), v, v.Root(), Logical, nil)
	if s.Current.State != Complete || s.Current.Bytes != 0 || len(s.Children) != 1 || s.Children[0].State != Excluded {
		t.Fatalf("junction scan = %+v", s)
	}
	attempt := Scan(t.Context(), v, s.Children[0].ID, Logical, nil)
	if attempt.Current.State != Unavailable || attempt.Visited != 0 {
		t.Fatalf("explicit junction target = %+v", attempt)
	}
}

func TestWindowsAccessDenialDoesNotStopScan(t *testing.T) {
	v := testVolume(t)
	sealed := filepath.Join(v.root, "sealed")
	mkdir(t, sealed)
	write(t, filepath.Join(sealed, "hidden"), "unavailable")
	write(t, filepath.Join(v.root, "visible"), "123")
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	me, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	id, err := me.User.Sid.String()
	if err != nil {
		t.Fatal(err)
	}
	sid := "*" + id
	// Only the disposable fixture gets a deny ACE for directory listing.
	if out, err := exec.Command("icacls.exe", sealed, "/deny", sid+":(RD)").CombinedOutput(); err != nil {
		t.Fatalf("deny fixture listing: %v (%s)", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("icacls.exe", sealed, "/remove:d", sid).CombinedOutput(); err != nil {
			t.Errorf("restore fixture listing: %v (%s)", err, out)
		}
	})
	s := Scan(t.Context(), v, v.Root(), Logical, nil)
	children := childrenByName(s)
	if s.Current.State != Partial || s.Current.Bytes != 3 || s.Issues != 1 || children["sealed"].State != Unavailable || children["visible"].State != Complete {
		t.Fatalf("scan with access-denied child = %+v", s)
	}
}
