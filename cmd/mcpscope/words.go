package main

import (
	"fmt"
	"strings"

	"github.com/brandonwie/mcpscope/internal/term"
)

// The words that people see. JSON output keeps the internal names.
var agentNames = map[string]string{
	"claude": "Claude Code", "codex": "Codex", "agy": "Antigravity", "opencode": "OpenCode",
	"cursor": "Cursor", "vscode": "VS Code", "claude_desktop": "Claude Desktop",
	"all": "all agents", // the whole folder of a repository
}

func agentName(id string) string {
	if name := agentNames[id]; name != "" {
		return name
	}
	return id
}

func agentNamesOf(ids []string) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = agentName(id)
	}
	return join(names)
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func join(names []string) string { return strings.Join(names, ", ") }

// inWords lists names for a sentence, such as "web-app, docs-site and api-server".
func inWords(names []string) string {
	if len(names) < 2 {
		return join(names)
	}
	return join(names[:len(names)-1]) + " and " + names[len(names)-1]
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// mark colours a check result. The word itself stays, so colour is never the only sign.
func mark(p *term.Printer, status string) string {
	switch status {
	case "ok":
		return p.Green(status)
	case "fail":
		return p.Red(status)
	default:
		return p.Yellow(status)
	}
}

// sentence starts an error text with a capital letter, for output that is not an error.
func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
