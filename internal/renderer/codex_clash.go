package renderer

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// CodexClashes returns the servers for which a change would stop Codex in a repository. Codex puts
// its own settings and the file in the folder together, key by key. When one of them has a command
// for a server and the other has an address, Codex does not start there at all. Its settings belong
// to the user, so MCPScope names the server and changes nothing.
//
// A clash that was there before the change does not stop it, and settings that MCPScope cannot read
// do not either.
func CodexClashes(before, after *manifest.Manifest, slug string, opts Options) []Action {
	dir := opts.CodexHome
	if dir == "" {
		dir = os.Getenv("CODEX_HOME")
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		dir = filepath.Join(home, ".codex")
	}
	path := filepath.Join(dir, "config.toml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	own, err := CodexServerTables(string(raw))
	if err != nil {
		return nil
	}
	var clashes []Action
	was, will := codexForms(before, slug), codexForms(after, slug)
	for _, name := range sortedKeys(will) {
		form := codexForm(own[name])
		if form == "" || form == will[name] || was[name] == will[name] {
			continue
		}
		clashes = append(clashes, Action{
			Repo: slug, Vendor: "codex", Path: path, Status: "refused_foreign",
			Detail: "it has " + form + " for " + name + ", and MCPScope has " + will[name] + " for it. Codex does not start in a folder with both",
			Repair: "codex mcp remove " + name,
		})
	}
	return clashes
}

// codexForms tells what the tables have that MCPScope writes for Codex in a repository.
func codexForms(m *manifest.Manifest, slug string) map[string]string {
	forms := map[string]string{}
	repo := m.Repos[slug]
	if !slices.Contains(repo.Vendors, "codex") {
		return forms
	}
	r := &reconciler{Options: Options{BinaryPath: "mcpscope"}, m: m, slug: slug, repo: repo}
	tables := r.servers("", "codex")
	for name := range repo.Servers {
		if offInCodex(m, repo, name) {
			tables[name] = r.entry("", "codex", name, m.Servers[name])
		}
	}
	for name, table := range tables {
		forms[name] = codexForm(table)
	}
	return forms
}

// codexForm tells in words how Codex reaches a server, or "" when its table does not say.
func codexForm(table any) string {
	fields, _ := table.(map[string]any)
	switch {
	case fields["command"] != nil:
		return "a command"
	case fields["url"] != nil:
		return "an address"
	}
	return ""
}
