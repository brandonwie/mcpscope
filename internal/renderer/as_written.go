package renderer

import (
	"cmp"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

var plainToken = regexp.MustCompile(`^Bearer [\w.~+/=-]+$`)

// asWritten reports whether an entry is to the last value what MCPScope writes for a server. One that leads to MCPScope can
// be for another repository or another folder, have an earlier access token, or start the tool from another place. It
// names all of that itself. The rest has to be as MCPScope writes it now, or as version 0.3 did.
func (r *reconciler) asWritten(v, wt, name string, value any) bool {
	entry, _ := value.(map[string]any)
	headers, _ := entry["headers"].(map[string]any)
	folder, _ := headers["X-MCPScope-Worktree"].(string)
	started, _ := entry["cwd"].(string)
	if dir := cmp.Or(folder, started); filepath.IsAbs(dir) {
		wt = dir
	}
	then := *r
	if token, _ := headers["Authorization"].(string); plainToken.MatchString(token) {
		then.token = strings.TrimPrefix(token, "Bearer ")
	}
	tool, _ := entry["command"].(string)
	if list, _ := entry["command"].([]any); len(list) > 0 { // of OpenCode
		tool, _ = list[0].(string)
	}
	slug, id, here := leadsTo(value)
	if here && filepath.IsAbs(tool) {
		then.BinaryPath = tool
	}
	then.slug = cmp.Or(slug, r.slug)

	srv, known := r.m.Servers[name]
	if here {
		srv.BrokerID = id
	}
	switch known = known || name == manifest.GatewayServerName; {
	case known:
	case !here:
		return false
	case tool == "" && folder == "":
		srv.Transport = "http"
	case tool == "":
		srv.Transport, srv.StdioMode, srv.AllowDaemonStdio = "stdio", "daemon_managed", true
	default:
		srv.Transport = "stdio"
	}
	want := then.entry(wt, v, name, srv)
	if !known && tool != "" { // nothing else tells how the command was
		for _, key := range []string{"command", "args", "env", "environment", "env_vars", "startup_timeout_sec"} {
			if entry[key] != nil {
				want[key] = entry[key]
			}
		}
	}
	if v == "codex" && entry["enabled"] == false && offInCodex(r.m, r.repo, name) {
		want["enabled"] = false
	}
	if entryHash(value) == entryHash(want) {
		return true
	}
	// Version 0.3 wrote all variables for every agent, and it named no folder for a command.
	delete(want, "cwd")
	delete(want, "env_vars")
	if _, _, env := then.stdio(name, srv); tool != "" && len(env) > 0 {
		if v == "opencode" {
			want["environment"] = env
		} else {
			want["env"] = env
		}
	}
	return entryHash(value) == entryHash(want)
}
