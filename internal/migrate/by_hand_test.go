package migrate

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Somebody gave an entry another name and address, and Git sees the file. Connecting leaves it alone, and the report
// named this same connection as the way out.
func TestAConnectionNamesWhatIsLeftForAPerson(t *testing.T) {
	s := newSandbox(t)
	s.save(catalog("notion"))
	web := s.newRepo("web-app")
	s.connect(web, with("notion"))
	file := filepath.Join(web, ".mcp.json")
	s.write(file, strings.NewReplacer(`"notion"`, `"my-notion"`, "/s/notion", "/my/notion").Replace(s.read(file)))
	s.write(filepath.Join(web, ".gitignore"), "!.mcp.json\n")

	fallback := func(o *AdoptOptions) { o.ClaudeLocalFallback = true }
	want := []string{"~/web-app/.mcp.json: Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.mcp.json in line 1. " +
		"MCPScope cannot take my-notion out of ~/web-app/.mcp.json, so do that by hand first. Repair it with: mcpscope render --repo web-app"}
	for _, change := range [][]func(*AdoptOptions){{fallback, dryRun}, {fallback}, {}} {
		if rep := s.connect(web, change...); !slices.Equal(rep.Notes, want) {
			t.Errorf("got\n%q\nwant\n%q", rep.Notes, want)
		}
	}
	s.write(file, `{"mcpServers": {}}`)
	if rep := s.connect(web); len(rep.Notes) > 0 {
		t.Errorf("the entry is gone: %q", rep.Notes)
	}
}
