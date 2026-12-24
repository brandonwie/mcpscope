package main

import "syscall"

// waitForHangup returns nil when the program that reads from fd has closed its end.
func waitForHangup(fd int) error {
	poll, err := syscall.EpollCreate1(syscall.EPOLL_CLOEXEC)
	if err != nil {
		return err
	}
	defer syscall.Close(poll)
	// This asks for no event. Linux always reports the two that say that the other end is gone.
	if err := syscall.EpollCtl(poll, syscall.EPOLL_CTL_ADD, fd, &syscall.EpollEvent{Fd: int32(fd)}); err != nil {
		return err
	}
	events := make([]syscall.EpollEvent, 1)
	for {
		n, err := syscall.EpollWait(poll, events, -1)
		if n > 0 {
			return nil
		}
		if err != nil && err != syscall.EINTR {
			return err
		}
	}
}
