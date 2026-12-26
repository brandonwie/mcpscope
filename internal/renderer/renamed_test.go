package renderer

import (
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// People give an entry another name. It still leads to MCPScope, with the access token in it, but no list has
// that name. After a disconnect it was still there, and the report called the files clean.
func TestAnEntryUnderAnotherName(t *testing.T) {
	for _, shim := range []bool{false, true} {
		r := newSharedRepo(t)
		before := r.files()
		if shim { // the command names the server
			r.m.Servers["notion"] = manifest.ServerConfig{Transport: "stdio", Command: "notion-mcp", StdioMode: "shim"}
		}
		r.render(Options{})
		for _, rel := range r.configs {
			text := r.read(rel)
			if rel == ".codex/config.toml" {
				text = strings.Replace(text, "[mcp_servers.notion]", "[mcp_servers.notion-mine]", 1)
			} else {
				text = strings.Replace(text, `"notion": {`, `"notion-mine": {`, 1)
			}
			r.write(rel, text)
		}
		r.render(Options{}) // the copy works, so it stays
		for _, server := range []string{"notion", "notion-mine"} {
			r.has(".", server)
		}
		r.clean()
		r.same("after the clean", r.files(), before)
	}
}
