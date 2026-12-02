package terminal

import (
	"errors"
	"io"
	"os"
)

const (
	Up rune = -1 - iota
	Down
	Left
	Right
)

const enterScreen = "\x1b[?1049h\x1b[?25l"
const leaveScreen = "\x1b[0m\x1b[?1049l\x1b[?25h"

type Session struct {
	Events <-chan Event
	Size   func() (int, int, error)
	Close  func() error
}

type Pointer uint8

const (
	Move Pointer = iota + 1
	Select
	Inspect
	ZoomIn
	ZoomOut
)

type Event struct {
	Key     rune
	Pointer Pointer
	X, Y    int
	Paste   bool
}

func screen(sequence string) error {
	n, err := io.WriteString(os.Stdout, sequence)
	if err == nil && n != len(sequence) {
		return io.ErrShortWrite
	}
	return err
}

func session(size func() (int, int, error), restore func() error, input func(chan<- Event, <-chan struct{}), enable, disable string) (*Session, error) {
	if err := screen(enterScreen + enable); err != nil {
		return nil, errors.Join(err, screen(disable+leaveScreen), restore())
	}
	events := make(chan Event)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer close(events)
		input(events, stop)
	}()
	return &Session{Events: events, Size: size, Close: func() error {
		close(stop)
		<-done
		return errors.Join(screen(disable+leaveScreen), restore())
	}}, nil
}

func send(events chan<- Event, stop <-chan struct{}, event Event) bool {
	select {
	case events <- event:
		return true
	case <-stop:
		return false
	}
}
