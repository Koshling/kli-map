package terminal

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")
var setMode = kernel.NewProc("SetConsoleMode")
var consoleInfo = kernel.NewProc("GetConsoleScreenBufferInfo")
var wait = kernel.NewProc("WaitForSingleObject")
var read = kernel.NewProc("ReadConsoleInputW")

type coord struct{ x, y int16 }
type consoleScreen struct {
	size, cursor             coord
	attributes               uint16
	left, top, right, bottom int16
	maximum                  coord
}

type inputRecord struct {
	kind, padding                  uint16
	down                           uint32
	repeat, virtual, scan, unicode uint16
	modifiers                      uint32
}

type mouseRecord struct {
	position                  coord
	buttons, modifiers, flags uint32
}

func Open(wantMouse bool) (*Session, error) {
	in, out := os.Stdin.Fd(), os.Stdout.Fd()
	var inputMode, outputMode uint32
	if err := syscall.GetConsoleMode(syscall.Handle(in), &inputMode); err != nil {
		return nil, fmt.Errorf("console input: %w", err)
	}
	if err := syscall.GetConsoleMode(syscall.Handle(out), &outputMode); err != nil {
		return nil, fmt.Errorf("console output: %w", err)
	}
	change := func(handle uintptr, mode uint32) error {
		if ok, _, err := setMode.Call(handle, uintptr(mode)); ok == 0 {
			return err
		}
		return nil
	}
	if err := change(out, outputMode|5); err != nil {
		return nil, err
	}
	const mouseMode, extendedFlags, quickEdit, vtInput = 0x10, 0x80, 0x40, 0x200
	mouse := wantMouse && change(in, (inputMode|mouseMode|extendedFlags)&^(2|4|quickEdit|vtInput)) == nil
	if !mouse {
		if err := change(in, inputMode&^(2|4|vtInput)); err != nil {
			return nil, errors.Join(err, change(out, outputMode))
		}
	}
	return session(func() (int, int, error) {
		var info consoleScreen
		if ok, _, err := consoleInfo.Call(out, uintptr(unsafe.Pointer(&info))); ok == 0 {
			return 0, 0, err
		}
		return int(info.right) - int(info.left) + 1, int(info.bottom) - int(info.top) + 1, nil
	}, func() error {
		return errors.Join(change(in, inputMode), change(out, outputMode))
	}, func(events chan<- Event, stop <-chan struct{}) {
		var decoder utf16Input
		var buttons uint32
		for {
			select {
			case <-stop:
				return
			default:
			}
			status, _, _ := wait.Call(in, 100)
			if status == 258 { // WAIT_TIMEOUT
				continue
			}
			if status != 0 { // WAIT_OBJECT_0
				return
			}
			var record inputRecord
			var count uint32
			if ok, _, _ := read.Call(in, uintptr(unsafe.Pointer(&record)), 1, uintptr(unsafe.Pointer(&count))); ok == 0 {
				return
			}
			if count == 0 {
				continue
			}
			if record.kind == 2 && mouse {
				m := (*mouseRecord)(unsafe.Pointer(&record.down))
				action := mouseEvent(*m, &buttons)
				if action != 0 {
					var info consoleScreen
					if ok, _, _ := consoleInfo.Call(out, uintptr(unsafe.Pointer(&info))); ok != 0 {
						if !send(events, stop, Event{Pointer: action, X: int(m.position.x) - int(info.left), Y: int(m.position.y) - int(info.top)}) {
							return
						}
					}
				}
				continue
			}
			if record.kind != 1 || record.down == 0 {
				continue
			}
			key := decoder.feed(record.unicode)
			switch record.virtual {
			case 0x25:
				key = Left
			case 0x26:
				key = Up
			case 0x27:
				key = Right
			case 0x28:
				key = Down
			}
			if key != 0 {
				for range max(1, record.repeat) {
					if !send(events, stop, Event{Key: key}) {
						return
					}
				}
			}
		}
	}, "", "")
}

func mouseEvent(m mouseRecord, buttons *uint32) Pointer {
	pressed := m.buttons &^ *buttons
	*buttons = m.buttons & 0xffff
	switch m.flags {
	case 0, 2:
		switch {
		case pressed&1 != 0:
			return Select
		case pressed&2 != 0:
			return Inspect
		}
	case 1:
		return Move
	case 4:
		if int16(m.buttons>>16) > 0 {
			return ZoomIn
		}
		if int16(m.buttons>>16) < 0 {
			return ZoomOut
		}
	}
	return 0
}
