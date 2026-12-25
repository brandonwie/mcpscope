package daemon

import (
	"encoding/binary"
	"os"
	"syscall"
	"time"
)

// eventSource tells when an entry of a folder comes or goes. It is an inotify file, and the number of a folder is
// that of its watch.
type eventSource struct{ file *os.File }

func newEventSource() (*eventSource, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	return &eventSource{os.NewFile(uintptr(fd), "inotify")}, nil
}

func (s *eventSource) close() { _ = s.file.Close() }

func (s *eventSource) add(folder string) (id int, err error) {
	return s.with(func(fd int) (int, error) {
		return syscall.InotifyAddWatch(fd, folder, syscall.IN_CREATE|syscall.IN_DELETE|syscall.IN_MOVED_TO|syscall.IN_MOVED_FROM|goneFlags|syscall.IN_ONLYDIR)
	})
}

const goneFlags = syscall.IN_DELETE_SELF | syscall.IN_MOVE_SELF

func (s *eventSource) remove(id int) {
	_, _ = s.with(func(fd int) (int, error) { return syscall.InotifyRmWatch(fd, uint32(id)) })
}

// with keeps the file open during a call.
func (s *eventSource) with(call func(fd int) (int, error)) (n int, err error) {
	raw, err := s.file.SyscallConn()
	if err != nil {
		return 0, err
	}
	if e := raw.Control(func(fd uintptr) { n, err = call(int(fd)) }); e != nil {
		return 0, e
	}
	return n, err
}

// wait returns the folders with a change, and whether the folder itself is gone.
func (s *eventSource) wait(limit time.Duration) map[int]bool {
	_ = s.file.SetReadDeadline(time.Now().Add(limit))
	buf := make([]byte, 16<<10)
	n, _ := s.file.Read(buf)
	changed := map[int]bool{}
	for buf = buf[:max(n, 0)]; len(buf) >= syscall.SizeofInotifyEvent; {
		// Each event has the number, the kind, a cookie, and a name with its length before it.
		id, kind, name := binary.NativeEndian.Uint32(buf), binary.NativeEndian.Uint32(buf[4:]), binary.NativeEndian.Uint32(buf[12:])
		changed[int(id)] = changed[int(id)] || kind&(goneFlags|syscall.IN_IGNORED) != 0
		buf = buf[syscall.SizeofInotifyEvent+int(name):]
	}
	return changed
}
