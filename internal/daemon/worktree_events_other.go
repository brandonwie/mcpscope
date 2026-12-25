//go:build !darwin && !linux

package daemon

import (
	"errors"
	"time"
)

// eventSource has no events on this system, so the looks of the watcher have to do.
type eventSource struct{}

func newEventSource() (*eventSource, error)          { return nil, errors.ErrUnsupported }
func (*eventSource) close()                          {}
func (*eventSource) add(string) (int, error)         { return 0, errors.ErrUnsupported }
func (*eventSource) remove(int)                      {}
func (*eventSource) wait(time.Duration) map[int]bool { return nil }
