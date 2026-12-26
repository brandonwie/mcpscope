package renderer

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The file of Codex can stay after Codex was taken out of the agents: an older version left it there, or the
// person changed the settings by hand. Codex still reads it, so it can still not start because of it.
func TestAFileThatStayedCanStopCodex(t *testing.T) {
	r := newSharedRepo(t)
	r.withServers()
	r.render(Options{})
	r.ownCodex("[mcp_servers.notion]\ncommand = \"notion\"\n")
	written := r.read(codexFile)
	want := []CodexClash{{"notion", "a command", "an address"}}
	stops := func() []CodexClash { return codexServers(r.opts.forAllWork("codex")).Clashes(r.m, "web-app", r.dir) }

	for name, agents := range map[string][]string{"without Codex": {"claude"}, "read only": {}} {
		r.m = r.changed(func(_ *manifest.Manifest, repo *manifest.RepoConfig) { repo.Vendors = agents })
		if got := stops(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Codex does not start because of %+v, and not because of %+v", name, want, got)
		}
		_, unmarked, _ := strings.Cut(written, "\n")
		r.write(codexFile, unmarked)
		if got := stops(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s, a table that leads to MCPScope without its mark: %+v", name, got)
		}
		r.write(codexFile, "[mcp_servers.notion]\nurl = \"https://mcp.notion.com/mcp\"\n")
		if got := stops(); len(got) != 0 {
			t.Errorf("%s, a table that is not from MCPScope: %+v", name, got)
		}
		if err := os.Remove(filepath.Join(r.dir, codexFile)); err != nil {
			t.Fatal(err)
		}
		if got := stops(); len(got) != 0 {
			t.Errorf("%s, no file: %+v", name, got)
		}
		r.write(codexFile, written)
	}
}
