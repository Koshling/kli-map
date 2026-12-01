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
	Keys  <-chan rune
	Size  func() (int, int, error)
	Close func() error
}

func screen(sequence string) error {
	n, err := io.WriteString(os.Stdout, sequence)
	if err == nil && n != len(sequence) {
		return io.ErrShortWrite
	}
	return err
}

func session(size func() (int, int, error), restore func() error, input func(chan<- rune, <-chan struct{})) (*Session, error) {
	if err := screen(enterScreen); err != nil {
		return nil, errors.Join(err, screen(leaveScreen), restore())
	}
	keys := make(chan rune)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		defer close(keys)
		input(keys, stop)
	}()
	return &Session{Keys: keys, Size: size, Close: func() error {
		close(stop)
		<-done
		return errors.Join(screen(leaveScreen), restore())
	}}, nil
}

func send(keys chan<- rune, stop <-chan struct{}, key rune) bool {
	select {
	case keys <- key:
		return true
	case <-stop:
		return false
	}
}
