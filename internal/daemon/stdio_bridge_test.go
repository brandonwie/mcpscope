package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// T50: the background service starts without a shell, so its PATH does not have the folder of the
// user's tools. A command often needs such a folder a second time, for the program that runs it. The
// user can also have an own program with the name of one of the system, as many have a python3.
func TestLocalCommandIsFoundWhereTheShellFindsIt(t *testing.T) {
	home := t.TempDir()
	tools, root := filepath.Join(home, "tools"), filepath.Join(home, "web-app")
	noErr(t, os.Mkdir(tools, 0o755))
	noErr(t, os.Mkdir(root, 0o755))
	script := func(file, text string) { noErr(t, os.WriteFile(file, []byte(text), 0o755)) }
	script(filepath.Join(home, "shell"), "#!/bin/sh\necho x >> "+home+"/starts\necho 'Welcome back!'\nexport PATH="+tools+":$PATH\neval \"$4\"\n")
	script(filepath.Join(tools, "fake-runtime"), "#!/bin/sh\nexec /bin/sh \"$@\"\n")
	const server = `#!/usr/bin/env fake-runtime
i=0
while [ "$i" -lt 20 ] && read -r line; do
  i=$((i+1))
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/initialized*) ;;
    *) printf '{"jsonrpc":"2.0","id":%s,"result":{"tools":[{"name":"query"}]}}\n' "$id";;
  esac
done
`
	script(filepath.Join(tools, "fake-mcp"), server)
	script(filepath.Join(tools, "cat"), server)
	t.Setenv("HOME", home)
	t.Setenv("SHELL", filepath.Join(home, "shell"))
	t.Setenv("PATH", "/usr/bin:/bin")
	local := func(command string, env map[string]string) manifest.ServerConfig {
		return manifest.ServerConfig{Transport: "stdio", Command: command, Env: env, StdioMode: "daemon_managed", AllowDaemonStdio: true}
	}
	m := webApp(map[string]manifest.ServerConfig{"playwright": local("fake-mcp", nil), "figma": local("cat", nil), "github": local("fake-mcp", map[string]string{"PATH": "/usr/bin:/bin"})})
	repo := m.Repos["web-app"]
	repo.Path = root
	m.Repos["web-app"] = repo
	d, client := startEventDaemon(t, Options{WorktreeWatchInterval: -1}, m)
	starts := func() int {
		raw, _ := os.ReadFile(filepath.Join(home, "starts"))
		return strings.Count(string(raw), "x")
	}
	if n := starts(); n != 0 {
		t.Fatalf("the service asked the shell %d times before it needs a command", n)
	}
	for _, server := range []string{"playwright", "figma"} {
		if answer := asAgent(t, d, server, "tools/list", "{}"); !strings.Contains(answer, `"query"`) {
			t.Errorf("%s: %s %+v", server, answer, lastActivity(t, client))
		}
	}
	// The settings of a server come first.
	if answer := asAgent(t, d, "github", "tools/list", "{}"); !strings.Contains(answer, "The command fake-mcp is not installed") {
		t.Errorf("a server with its own PATH: %s", answer)
	}
	if n := starts(); n != 1 {
		t.Errorf("the service asked the shell %d times", n)
	}
}
