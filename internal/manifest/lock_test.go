package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestWithLockDoesNotWaitForGood(t *testing.T) {
	notice, limit := lockNotice, lockLimit
	t.Cleanup(func() { lockNotice, lockLimit = notice, limit })
	lockNotice, lockLimit = time.Millisecond, 100*time.Millisecond

	path := filepath.Join(t.TempDir(), "manifest.json")
	other, err := os.Create(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ran := false
	work := func() error { ran = true; return nil }
	if err := WithLock(path, work); err == nil || !strings.Contains(err.Error(), "another mcpscope command") || ran {
		t.Fatalf("a writer that hangs: %v, ran %v", err, ran)
	}

	lockLimit = 10 * time.Second
	released := make(chan error, 1)
	time.AfterFunc(50*time.Millisecond, func() { released <- syscall.Flock(int(other.Fd()), syscall.LOCK_UN) })
	if err := WithLock(path, work); err != nil || !ran {
		t.Fatalf("a writer that is done after a moment: %v, ran %v", err, ran)
	}
	if err := <-released; err != nil {
		t.Fatal(err)
	}
}
