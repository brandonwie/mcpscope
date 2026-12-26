package renderer

import (
	"cmp"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

var plainToken = regexp.MustCompile(`^Bearer [\w.~+/=-]+$`)

// onlyOff reports whether a table of Codex only says that its server is off.
func onlyOff(value any) bool { return entryHash(value) == entryHash(map[string]any{"enabled": false}) }

// asWritten reports whether an entry is to the last value what MCPScope writes for a server. One that leads to MCPScope can
// be for another repository or another folder, have an earlier access token, or start the tool from another place. It
// names all of that itself, and it shows how its agent reaches the server. The rest has to be as MCPScope writes it now,
// or as version 0.3 did.
func (r *reconciler) asWritten(v, wt, name string, value any) bool {
	entry, _ := value.(map[string]any)
	if v == "codex" && onlyOff(value) {
		_, on := r.servers(wt, v)[name]
		return !on // version 0.3 wrote nothing else for a server that is off
	}
	slug, id, here := leadsTo(value)
	srv, known := r.m.Servers[name]
	if here && !pointsHere(r.m, name, value) || !here && !known { // somebody gave it this name, or nothing tells how it was
		return false
	}
	headers, _ := entry["headers"].(map[string]any)
	folder, _ := headers["X-MCPScope-Worktree"].(string)
	if folder != "" { // every form of the header is right that leads to the folder
		meant := manifest.HeaderFolders(folder)
		if folder = meant[0]; slices.Contains(meant, wt) {
			folder = wt
		}
		entry, headers = maps.Clone(entry), maps.Clone(headers)
		headers["X-MCPScope-Worktree"] = manifest.InHeader(folder)
		if entry["headers"], value = headers, entry; entry["http_headers"] != nil { // of Codex
			entry["http_headers"] = headers
		}
	}
	started, _ := entry["cwd"].(string)
	if dir := cmp.Or(folder, started); filepath.IsAbs(dir) {
		// MCPScope only names a repository or a worktree. One that is gone can have been one.
		_, err := os.Stat(dir)
		if common, _ := gitrepo.CommonDir(dir); common != "" || errors.Is(err, os.ErrNotExist) {
			wt = dir
		}
	}
	then := *r
	then.slug = cmp.Or(slug, r.slug)
	if token, _ := headers["Authorization"].(string); plainToken.MatchString(token) {
		then.token = strings.TrimPrefix(token, "Bearer ")
	}
	tool, _ := entry["command"].(string)
	if list, _ := entry["command"].([]any); len(list) > 0 { // of OpenCode
		tool, _ = list[0].(string)
	}
	switch {
	case !here:
	case entry["url"] == nil:
		srv.Transport, srv.StdioMode = "stdio", "shim"
		if filepath.IsAbs(tool) {
			then.BinaryPath = tool
		}
	case folder != "":
		srv.Transport, srv.StdioMode, srv.AllowDaemonStdio, srv.BrokerID = "stdio", "daemon_managed", true, id
	default:
		srv.Transport, srv.BrokerID = "http", id
	}
	want := then.entry(wt, v, name, srv)
	if !known && entry["url"] == nil { // nothing else tells how the command was
		for _, key := range []string{"command", "args", "env", "environment", "env_vars", "startup_timeout_sec"} {
			if entry[key] != nil {
				want[key] = entry[key]
			}
		}
	}
	if on, said := entry["enabled"].(bool); v == "codex" && said && (on || offInCodex(r.m, r.repo, name)) {
		want["enabled"] = on // see turnOn
	}
	if entryHash(value) == entryHash(want) {
		return true
	}
	// Version 0.3 wrote all variables for every agent, and it named no folder for a command.
	delete(want, "cwd")
	delete(want, "env_vars")
	if _, _, env := then.stdio(name, srv); len(env) > 0 {
		if v == "opencode" {
			want["environment"] = env
		} else {
			want["env"] = env
		}
	}
	return entryHash(value) == entryHash(want)
}
