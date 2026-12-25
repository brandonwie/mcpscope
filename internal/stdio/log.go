package stdio

import (
	"os"
	"path/filepath"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// LogFile is the file with what the service gets from the standard error of local server id.
func LogFile(stateDir, id string) string {
	return filepath.Join(manifest.LogsDir(stateDir), "stdio-"+id+".log")
}

// Messages returns the LogFile of a server that wrote something, or an empty string.
func Messages(stateDir, id string) string {
	file := LogFile(stateDir, id)
	if fi, err := os.Stat(file); err != nil || fi.Size() == 0 {
		return ""
	}
	return file
}
