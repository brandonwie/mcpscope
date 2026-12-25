package daemon

import (
	"syscall"
	"time"
)

// eventSource tells when an entry of a folder comes or goes. It is a kqueue, and the number of a folder is that
// of an open file.
type eventSource struct{ queue int }

func newEventSource() (*eventSource, error) {
	queue, err := syscall.Kqueue()
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(queue)
	return &eventSource{queue}, nil
}

func (s *eventSource) close() { _ = syscall.Close(s.queue) }

func (s *eventSource) add(folder string) (id int, err error) {
	const eventsOnly = 0x8000 // O_EVTONLY: somebody can still eject the disk.
	fd, err := syscall.Open(folder, eventsOnly|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	want := make([]syscall.Kevent_t, 1)
	syscall.SetKevent(&want[0], fd, syscall.EVFILT_VNODE, syscall.EV_ADD|syscall.EV_CLEAR)
	want[0].Fflags = syscall.NOTE_WRITE | goneFlags
	if _, err := syscall.Kevent(s.queue, want, nil, nil); err != nil {
		_ = syscall.Close(fd)
		return 0, err
	}
	return fd, nil
}

const goneFlags = syscall.NOTE_DELETE | syscall.NOTE_RENAME | syscall.NOTE_REVOKE

func (s *eventSource) remove(id int) { _ = syscall.Close(id) }

// wait returns the folders with a change, and whether the folder itself is gone.
func (s *eventSource) wait(limit time.Duration) map[int]bool {
	events, timeout := make([]syscall.Kevent_t, 16), syscall.NsecToTimespec(int64(limit))
	n, _ := syscall.Kevent(s.queue, nil, events, &timeout) // A signal can end it early.
	changed := map[int]bool{}
	for _, ev := range events[:max(n, 0)] {
		changed[int(ev.Ident)] = ev.Fflags&goneFlags != 0
	}
	return changed
}
