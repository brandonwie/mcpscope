package failure

import (
	"io"
	"os"
	"strings"
)

// LastWords returns the error with which the service ended, from its log. It is "" when something else
// stands at the end: then the service ran, and somebody stopped it.
func LastWords(log string) string {
	f, err := os.Open(log)
	if err != nil {
		return ""
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		_, _ = f.Seek(max(0, fi.Size()-8<<10), io.SeekStart)
	}
	end, _ := io.ReadAll(f)
	text := strings.TrimSpace(string(end))
	reason, ended := strings.CutPrefix(text[strings.LastIndexByte(text, '\n')+1:], "mcpscope: ")
	if !ended {
		return ""
	}
	return Clean(strings.TrimSuffix(reason, "."))
}
