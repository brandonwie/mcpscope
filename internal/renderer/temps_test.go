package renderer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A write that never ended leaves its file, and the next write in that folder takes it away. A
// write of this minute can be the one of another process.
func TestOldTempFilesLeave(t *testing.T) {
	root := t.TempDir()
	dir, neighbour := filepath.Join(root, "web-app[1]"), filepath.Join(root, "web-app1") // the brackets are no pattern
	old, fresh, other := filepath.Join(dir, ".mcpscope-1.tmp"), filepath.Join(dir, ".mcpscope-2.tmp"), filepath.Join(dir, "notes.tmp")
	mine, next := filepath.Join(dir, ".mcpscope-notes.tmp"), filepath.Join(neighbour, ".mcpscope-3.tmp") // names that somebody else gave
	for _, path := range []string{old, fresh, other, mine, next} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("Bearer fake"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	for _, path := range []string{old, other, mine, next} {
		if err := os.Chtimes(path, yesterday, yesterday); err != nil {
			t.Fatal(err)
		}
	}
	if err := atomicWriteFile(filepath.Join(dir, ".mcp.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("the old file is still there: %v", err)
	}
	for _, path := range []string{fresh, other, mine, next} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s is gone: %v", filepath.Base(path), err)
		}
	}
}
