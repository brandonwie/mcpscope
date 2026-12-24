package status

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// damage says in one line why MCPScope cannot use its settings. err is from loading the file.
func damage(path string, err error) string {
	if manifest.LegacyHomePending(path) {
		path = manifest.LegacyManifestPath()
	}
	if errors.Is(err, fs.ErrPermission) {
		return "MCPScope is not allowed to read its settings file " + ShortPath(path)
	}
	if inner := errors.Unwrap(err); inner != nil {
		err = inner // without the path
	}
	reason, at := err.Error(), int64(0)
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	if errors.As(err, &syntax) {
		at = syntax.Offset
	} else if errors.As(err, &kind) {
		reason, at = fmt.Sprintf("%s has a value of the wrong kind (%s)", kind.Field, kind.Value), kind.Offset
	}
	where := ""
	if raw, err := os.ReadFile(path); err == nil && 0 < at && at <= int64(len(raw)) {
		where = fmt.Sprintf(" in line %d", 1+bytes.Count(raw[:at-1], []byte("\n")))
	}
	return fmt.Sprintf("MCPScope's settings file %s is damaged%s: %s", ShortPath(path), where, failure.Clean(reason))
}
