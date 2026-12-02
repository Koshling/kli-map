package terminal

import (
	"os"
	"strings"
	"testing"
)

func TestSessionRestoresModesAndScreen(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "screen")
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = previous; f.Close() }()
	restored := false
	restore := func() error { restored = true; return nil }
	input := func(_ chan<- Event, stop <-chan struct{}) { <-stop }
	s, err := session(nil, restore, input, "enable", "disable")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil || !restored {
		t.Fatal("normal close failed", err)
	}
	data, err := os.ReadFile(f.Name())
	if err != nil || !strings.HasSuffix(string(data), "disable"+leaveScreen) {
		t.Fatal("missing screen cleanup", err)
	}
	restored = false
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = session(nil, restore, input, "enable", "disable"); err == nil || !restored {
		t.Fatal("failed initialization did not restore modes")
	}
}
