package renderer

import (
	"os"
	"syscall"
)

// WriteOut gives the text of a file to the disk before everything that comes later, such as the new name of the
// file. So after a power failure the old text is there or the new one. Sync does more: it waits until the disk
// has it for sure. That takes up to a hundredth of a second for each file, and an agent can wait for the next one.
func WriteOut(f *os.File) error {
	const barrier = 85 // F_BARRIERFSYNC
	if syscall.FcntlFlock(f.Fd(), barrier, nil) == nil {
		return nil
	}
	return f.Sync() // Not every disk and network drive has it.
}
