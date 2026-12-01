package terminal

import (
	"errors"
	"os"
	"syscall"
	"time"
	"unsafe"
)

type windowSize struct{ rows, cols, x, y uint16 }

func ioctl(fd, request uintptr, data unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(data))
	if errno != 0 {
		return errno
	}
	return nil
}

func Open() (*Session, error) {
	var old syscall.Termios
	if err := ioctl(os.Stdin.Fd(), syscall.TCGETS, unsafe.Pointer(&old)); err != nil {
		return nil, err
	}
	size := func() (int, int, error) {
		var size windowSize
		err := ioctl(os.Stdout.Fd(), syscall.TIOCGWINSZ, unsafe.Pointer(&size))
		return int(size.cols), int(size.rows), err
	}
	if _, _, err := size(); err != nil {
		return nil, err
	}
	fd, err := syscall.Open("/proc/self/fd/0", syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	mode := old
	mode.Lflag &^= syscall.ECHO | syscall.ICANON
	mode.Cc[syscall.VMIN], mode.Cc[syscall.VTIME] = 1, 0
	if err := ioctl(uintptr(fd), syscall.TCSETS, unsafe.Pointer(&mode)); err != nil {
		return nil, errors.Join(err, syscall.Close(fd))
	}
	return session(size, func() error {
		return errors.Join(ioctl(uintptr(fd), syscall.TCSETS, unsafe.Pointer(&old)), syscall.Close(fd))
	}, func(keys chan<- rune, stop <-chan struct{}) {
		poll := pollFD{fd: int32(fd), events: 1}
		var parser keyParser
		var bytes [64]byte
		for {
			select {
			case <-stop:
				return
			default:
			}
			delay := 100 * time.Millisecond
			if parser.escape != 0 {
				delay = 40 * time.Millisecond
			}
			timeout := syscall.NsecToTimespec(int64(delay))
			n, _, errno := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&poll)), 1, uintptr(unsafe.Pointer(&timeout)), 0, 0, 0)
			if errno == syscall.EINTR {
				continue
			}
			if errno != 0 {
				return
			}
			if n == 0 {
				if parser.escape == 1 && !send(keys, stop, 27) {
					return
				}
				parser.escape = 0
				continue
			}
			read, err := syscall.Read(fd, bytes[:])
			if err == syscall.EINTR || err == syscall.EAGAIN {
				continue
			}
			if err != nil || read == 0 {
				return
			}
			for _, b := range bytes[:read] {
				for _, key := range parser.feed(b) {
					if key != 0 && !send(keys, stop, key) {
						return
					}
				}
			}
		}
	})
}

type pollFD struct {
	fd              int32
	events, revents int16
}

type keyParser struct{ escape uint8 }

func (p *keyParser) feed(b byte) [2]rune {
	switch p.escape {
	case 1:
		p.escape = 0
		if b == '[' || b == 'O' {
			p.escape = 2
			return [2]rune{}
		}
		if b == 27 {
			p.escape = 1
			return [2]rune{27}
		}
		return [2]rune{27, rune(b)}
	case 2:
		if b >= 0x40 && b <= 0x7e {
			p.escape = 0
			if b >= 'A' && b <= 'D' {
				return [2]rune{[4]rune{Up, Down, Right, Left}[b-'A']}
			}
		}
		return [2]rune{}
	}
	if b == 27 {
		p.escape = 1
		return [2]rune{}
	}
	return [2]rune{rune(b)}
}
