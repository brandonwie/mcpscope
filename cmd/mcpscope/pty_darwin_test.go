package main

import (
	"os"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// openPTY makes a terminal: the window that a person looks at, and the inside for a command.
func openPTY(t *testing.T) (window, inside *os.File) {
	t.Helper()
	window, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	var name [128]byte
	for _, request := range []uintptr{syscall.TIOCPTYGRANT, syscall.TIOCPTYUNLK, syscall.TIOCPTYGNAME} {
		if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, window.Fd(), request, uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
			t.Fatal(errno)
		}
	}
	path, _, _ := strings.Cut(string(name[:]), "\x00")
	if inside, err = os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		inside.Close()
		window.Close()
	})
	return window, inside
}
