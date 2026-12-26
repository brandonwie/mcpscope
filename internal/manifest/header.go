package manifest

import (
	"fmt"
	"net/url"
	"strings"
)

// Claude Code puts a variable in the place of ${NAME} in a header, and OpenCode in the place of {env:NAME} and
// {file:NAME}. In a folder these are only letters.
var noVariable = strings.NewReplacer("${", "$%7B", "{env:", "%7Benv:", "{file:", "%7Bfile:")

// InHeader returns a folder for the header X-MCPScope-Worktree. A header holds only printable ASCII: Node and Bun refuse
// to send Korean letters, or send é as another byte, Codex leaves such a header out, and blanks at the ends are cut off.
// So these are percent-encoded, and the percent sign too. Every other folder stays as it is.
func InHeader(folder string) string {
	first, last := len(folder)-len(strings.TrimLeft(folder, " ")), len(strings.TrimRight(folder, " "))
	var b strings.Builder
	for i := 0; i < len(folder); i++ {
		if c := folder[i]; c < ' ' || c > '~' || c == '%' || c == ' ' && (i < first || i >= last) {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return noVariable.Replace(b.String())
}

// HeaderFolders returns the folders that the header can mean, the most likely one first. Up to version 0.4.0 the folder
// stood there as it is, so a percent sign can also be one of its letters.
func HeaderFolders(value string) []string {
	if folder, err := url.PathUnescape(value); err == nil && folder != value {
		return []string{folder, value}
	}
	return []string{value}
}
