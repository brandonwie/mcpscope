// Package words holds the words that people see, so that every text calls a thing by the same
// name. The JSON output keeps the internal names.
package words

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

var agents = map[string]string{
	"claude": "Claude Code", "codex": "Codex", "agy": "Antigravity", "opencode": "OpenCode",
	"cursor": "Cursor", "vscode": "VS Code", "claude_desktop": "Claude Desktop",
}

// Agent returns the name of an agent, or id itself when it is unknown.
func Agent(id string) string {
	if name := agents[id]; name != "" {
		return name
	}
	return id
}

// List joins names for a sentence: "notion", "notion and linear", "notion, linear and sentry".
func List(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

// LostSettings names the settings in the entry of an agent that go away when MCPScope takes over its server.
func LostSettings(server, path string, settings []string) string {
	last := len(settings) - 1
	names := settings[last]
	if last > 0 {
		names = strings.Join(settings[:last], ", ") + " and " + names
	}
	return "MCPScope does not keep " + names + " of " + server + " in " + Path(path) + "."
}

// Some is List for many names. It shows the first three: a repository can have a hundred worktrees.
func Some(names []string) string {
	if more := len(names) - 3; more > 0 {
		names = append(slices.Clone(names[:3]), fmt.Sprintf("%d more", more))
	}
	return List(names)
}

// Printable puts a space where a terminal would act on a character instead of showing it. Names and
// errors can come from the files and the servers of other people.
func Printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, text)
}

// Path writes a path in the home folder as ~/…
func Path(p string) string {
	return strings.Replace(manifest.ContractHome(p), "$HOME", "~", 1)
}

var plainPath = regexp.MustCompile(`^[\w~/.,:@%+-]+$`)

// ShellPath is Path for a command that people copy into a shell.
func ShellPath(p string) string {
	if short := Path(p); plainPath.MatchString(short) {
		return short
	}
	if full, err := manifest.ExpandHome(p); err == nil {
		p = full // a shell replaces neither ~ nor $HOME between quotes
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}
