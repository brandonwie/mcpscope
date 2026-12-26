package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
)

// Version 0.3 wrote its access token into a file that Git sees, and nobody but doctor said so. No try of the service
// ends that, so status does not wait for the third one, and it is more than a file that agents miss.
func TestStatusHearsAtOnceThatGitSeesTheToken(t *testing.T) {
	folders := realRepo(t, "a", "b")
	d, _ := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, watched(folders[0]))
	all := map[string]*repoSync{}
	look := func() []broker.Unwritten {
		t.Helper()
		d.refreshFolders()
		d.syncWorktrees(all)
		return d.health(true)["unwritten"].([]broker.Unwritten)
	}
	if told := look(); len(told) != 0 || !hasFiles(folders[2])() {
		t.Fatalf("status tells %+v", told)
	}

	// The main folder has another problem, and there the pass begins.
	noErr(t, os.WriteFile(filepath.Join(folders[0], ".mcp.json"), []byte(`{"mcpServers":{"notion":{"command":"other"}}}`), 0o600))
	runGitCmd(t, folders[1], "add", "-f", ".mcp.json", ".opencode/opencode.json")
	noErr(t, os.WriteFile(filepath.Join(folders[2], ".gitignore"), []byte("!.mcp.json\n"), 0o600))
	clear(all)
	again := "mcpscope adopt " + folders[0] + " --takeover-foreign --claude-local-fallback"
	const effect = "The command replaces entries that MCPScope did not write, after a backup."
	want := broker.Unwritten{Repo: "web-app", Folders: 3, Exposed: 3, Repair: "git -C " + folders[1] + " rm --cached -f .mcp.json .opencode/opencode.json && " + again, Effect: effect,
		Problem: filepath.Join(folders[1], ".mcp.json") + ": Git tracks this file with the access token of MCPScope in it, so MCPScope does not change it"}
	if told := look(); len(told) != 1 || told[0] != want {
		t.Fatalf("status tells %+v\nwant %+v", told, want)
	}

	// The file goes out of Git, and connecting again gives the service new settings. The other problems stay.
	runGitCmd(t, folders[1], "rm", "-q", "--cached", "-f", ".mcp.json", ".opencode/opencode.json")
	noErr(t, d.reloadManifest())
	want = broker.Unwritten{Repo: "web-app", Folders: 2, Exposed: 1, Repair: again, Effect: effect,
		Problem: filepath.Join(folders[2], ".mcp.json") + ": Git sees this file with the access token of MCPScope in it, because .gitignore has the rule !.mcp.json in line 1"}
	if told := look(); len(told) != 1 || told[0] != want {
		t.Fatalf("status tells %+v\nwant %+v", told, want)
	}
	noErr(t, os.Remove(filepath.Join(folders[2], ".gitignore")))
	all["web-app"].next = time.Now()
	if told := look(); len(told) != 1 || told[0].Exposed != 0 || !strings.Contains(told[0].Problem, "somebody changed") {
		t.Fatalf("status tells %+v", told)
	}
}
