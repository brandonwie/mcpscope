package main

import "syscall"

// waitForHangup returns nil when the program that reads from fd has closed its end.
func waitForHangup(fd int) error {
	queue, err := syscall.Kqueue()
	if err != nil {
		return err
	}
	defer syscall.Close(queue)
	// EV_CLEAR reports a state only once. Without it, this loop would run all the time while the
	// pipe has room.
	watch := []syscall.Kevent_t{{Ident: uint64(fd), Filter: syscall.EVFILT_WRITE, Flags: syscall.EV_ADD | syscall.EV_CLEAR}}
	events := make([]syscall.Kevent_t, 1)
	for {
		n, err := syscall.Kevent(queue, watch, events, nil)
		switch {
		case err == syscall.EINTR || err == nil && n == 0:
			continue
		case err != nil:
			return err
		case events[0].Flags&syscall.EV_ERROR != 0:
			return syscall.Errno(events[0].Data)
		case events[0].Flags&syscall.EV_EOF != 0:
			return nil
		}
		watch = nil // the queue has it now
	}
}
