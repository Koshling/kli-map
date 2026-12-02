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
	cache := SurveyCache{file: filepath.Join(t.TempDir(), "survey.jsonl"), mode: Logical}
	volumes := []Volume{v}
	before := ScanAtlas(t.Context(), v, v.Root(), Logical, nil)
	if err := cache.Save(t.Context(), volumes, map[ID]Snapshot{v.Root(): before}); err != nil {
		t.Fatal(err)
	}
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
	view := loadCache(t.Context(), cache, volumes)[v.Root()]
	if !view.Cached || view.Current.State != Partial || view.Current.Bytes != 3 ||
		view.UnavailableChildren != 1 || len(view.Children) != 1 || view.Children[0].Name != "visible" ||
		len(view.Previews) != 0 {
		t.Fatal("cache lost the accessible file or retained names or sizes from the denied directory")
	}
	for _, mode := range []SizeMode{Logical, Allocated} {
		s := ScanAtlas(t.Context(), v, v.Root(), mode, nil)
		children := childrenByName(s)
		visible, err := Detail(t.Context(), v, v.Root().child("visible"), mode)
		if err != nil || s.Current.State != Partial || s.Current.Bytes != visible.Bytes || s.Issues != 1 || !s.AccessDenied || children["sealed"].State != Unavailable {
			t.Fatalf("%s scan with access-denied child = %+v, detail error: %v", mode, s, err)
		}
	}
}

func TestAllocatedFastPathMatchesHandleQueries(t *testing.T) {
	v := testVolume(t)
	write(t, filepath.Join(v.root, "regular"), strings.Repeat("data", 8192))
	write(t, filepath.Join(v.root, "empty"), "")
	if err := os.Link(filepath.Join(v.root, "regular"), filepath.Join(v.root, "alias")); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(v.root, "sparse"))
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer f.Close()
		const fsctlSetSparse = 0x900c4
		var returned uint32
		if err := syscall.DeviceIoControl(syscall.Handle(f.Fd()), fsctlSetSparse, nil, 0, nil, 0, &returned, nil); err != nil {
			t.Logf("sparse fixture unavailable: %v", err)
		}
		if _, err := f.WriteAt([]byte("x"), 16<<20); err != nil {
			t.Fatal(err)
		}
	}()
	d, err := openRoot(v)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	h, err := openWindowsChild(d, "regular", false)
	if err != nil {
		t.Fatal(err)
	}
	var preferred fileInspector
	_, combined := preferred.allocatedInfo(h)
	syscall.CloseHandle(h)
	t.Logf("combined metadata query supported: %t", combined)
	legacy := fileInspector{legacyAllocation: true}
	for _, name := range []string{"regular", "alias", "empty", "sparse"} {
		fast, _, err := preferred.inspect(d, name, false, Allocated, false)
		slow, _, oldErr := legacy.inspect(d, name, false, Allocated, false)
		if err != nil || oldErr != nil || fast != slow {
			t.Fatalf("%s: preferred=%+v (%v), legacy=%+v (%v)", name, fast, err, slow, oldErr)
		}
	}
	var expected uint64
	for _, name := range []string{"alias", "empty", "sparse"} {
		info, _, err := legacy.inspect(d, name, false, Allocated, false)
		if err != nil {
			t.Fatal(err)
		}
		expected += info.bytes
	}
	view := ScanAtlas(t.Context(), v, v.Root(), Allocated, nil)
	if view.Current.State != Complete || view.Current.Bytes != expected || childrenByName(view)["regular"].Bytes != 0 {
		t.Fatalf("allocated aggregate or link owner differs: %+v", view)
	}
}
