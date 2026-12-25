package renderer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A write that never ended leaves its file, and the next write in that folder takes it away. A
// write of this minute can be the one of another process.
func TestOldTempFilesLeave(t *testing.T) {
	dir := t.TempDir()
	old, fresh, other := filepath.Join(dir, ".mcpscope-1.tmp"), filepath.Join(dir, ".mcpscope-2.tmp"), filepath.Join(dir, "notes.tmp")
	for _, path := range []string{old, fresh, other} {
		if err := os.WriteFile(path, []byte("Bearer fake"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	for _, path := range []string{old, other} {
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
	for _, path := range []string{fresh, other} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s is gone: %v", filepath.Base(path), err)
		}
	}
}
