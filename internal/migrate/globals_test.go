package migrate

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

// Claude Code writes its settings all day. A write in the middle of an edit was gone when that happened
// more than three times in a row.
func TestAnEditOfAGlobalConfigLosesNoOtherWrite(t *testing.T) {
	s := newSandbox(t)
	path := filepath.Join(s.home, ".claude.json")
	edit := func(writes int) (reads int, err error) {
		s.write(path, "start 0")
		err = editGlobal(path, func(now []byte) ([]byte, error) {
			if reads++; reads <= writes {
				s.write(path, fmt.Sprintf("start %d", reads))
			}
			return append(now, " and MCPScope"...), nil
		})
		return reads, err
	}
	if _, err := edit(6); err != nil || s.read(path) != "start 6 and MCPScope" {
		t.Errorf("%q %v", s.read(path), err)
	}
	reads, err := edit(1000)
	if !errors.Is(err, renderer.ErrFileChanged) || s.read(path) != fmt.Sprintf("start %d", reads) {
		t.Errorf("%q after %d reads: %v", s.read(path), reads, err)
	}
	if left, _ := filepath.Glob(filepath.Join(s.home, ".mcpscope-*")); len(left) > 0 {
		t.Errorf("%v", left)
	}
}
