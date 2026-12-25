package renderer

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/toml"
)

// CodexServers are the servers in the settings that a person has for Codex in every folder, by name. Codex
// puts each one together with the table of the same name in the file of a repository, key by key. So a key
// that only these settings have counts there too.
type CodexServers map[string]any

// CodexServersIn returns the servers of a document that toml.Parse has read.
func CodexServersIn(doc map[string]any) CodexServers {
	servers, _ := doc["mcp_servers"].(map[string]any)
	return servers
}

// codexServers returns the servers in a config file of Codex. It has none when it is missing, or when nobody
// can read it.
func codexServers(path string) CodexServers {
	raw, _ := os.ReadFile(path)
	doc, _ := toml.Parse(string(raw))
	return CodexServersIn(doc)
}

// codexSettings returns the path of the settings that a person has for Codex in every folder.
func (o Options) codexSettings() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(cmp.Or(o.CodexHome, os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex")), "config.toml")
}

// CodexClash is a server that has a command in one of two files of Codex, and an address in the other one.
type CodexClash struct {
	Server string
	Own    string // what the settings of the person have for it: "a command" or "an address"
	Ours   string // what MCPScope has for it
}

// ClashingServers names the servers.
func ClashingServers(clashes []CodexClash) []string {
	names := make([]string, len(clashes))
	for i, c := range clashes {
		names[i] = c.Server
	}
	return names
}

// RemoveFromCodex returns the command that takes these servers out of the settings of the person.
func RemoveFromCodex(clashes ...CodexClash) string {
	return "codex mcp remove " + strings.Join(ClashingServers(clashes), " && codex mcp remove ")
}

// against returns the servers that these settings reach in another way than the tables of MCPScope do.
func (s CodexServers) against(ours map[string]string) (clashes []CodexClash) {
	for _, name := range sortedKeys(ours) {
		if form := codexForm(s[name]); form != "" && form != ours[name] {
			clashes = append(clashes, CodexClash{name, form, ours[name]})
		}
	}
	return clashes
}

// Clashes returns the servers because of which Codex does not start in a folder of a repository. What the
// file there has counts, and not the manifest: MCPScope may not write every file, and a server that is off
// can stop Codex too.
func (s CodexServers) Clashes(m *manifest.Manifest, slug, dir string) []CodexClash {
	clashes := s.against(codexForms(m, slug))
	if len(clashes) == 0 {
		return nil
	}
	there := codexServers(filepath.Join(dir, agentFiles["codex"][0]))
	return slices.DeleteFunc(clashes, func(c CodexClash) bool { return codexForm(there[c.Server]) != c.Ours })
}

// LeftOut returns the servers that are on in a repository and that Codex leaves out in a folder of it. These
// settings turn them off, and the file there does not say yet that they are on: see turnOn. One that stops
// Codex is not among them.
func (s CodexServers) LeftOut(m *manifest.Manifest, slug, dir string) []string {
	names := slices.DeleteFunc(sortedKeys(onInCodex(m, slug)), func(name string) bool { return !s.turnsOff(name) })
	if len(names) == 0 {
		return nil
	}
	there := codexServers(filepath.Join(dir, agentFiles["codex"][0]))
	return slices.DeleteFunc(names, func(name string) bool {
		table, _ := there[name].(map[string]any)
		form, own := codexForm(table), codexForm(s[name])
		return form == "" || own != "" && own != form || table["enabled"] == true
	})
}

func (s CodexServers) turnsOff(name string) bool {
	table, _ := s[name].(map[string]any)
	return table["enabled"] == false
}

// comesOn reports whether a change turns on a server that these settings turn off.
func (s CodexServers) comesOn(before, after *manifest.Manifest, slug string) bool {
	was := onInCodex(before, slug)
	return slices.ContainsFunc(sortedKeys(onInCodex(after, slug)), func(name string) bool { return !was[name] && s.turnsOff(name) })
}

// onInCodex returns the names under which Codex finds the servers that are on in a repository. The gateway
// is one of them when a server comes through it.
func onInCodex(m *manifest.Manifest, slug string) map[string]bool {
	repo, on := m.Repos[slug], map[string]bool{}
	if !slices.Contains(repo.Vendors, "codex") {
		return on
	}
	tables, _ := enabledServersForVendor(m, repo, "codex")
	for name, toggle := range repo.Servers {
		switch {
		case !toggle.Enabled:
		case slices.Contains(tables, name):
			on[name] = true
		case toggle.EffectiveExposure() == "gateway" && repo.GatewayEnabled() && m.Servers[name].AllowsVendor("codex"):
			on[manifest.GatewayServerName] = true
		}
	}
	return on
}

// turnOn returns the servers whose table gets the line enabled = true: those that are on, and that the
// settings of the person turn off. A table that is as MCPScope writes it with this line keeps it, whatever
// these settings say by now. All others stay without it, so that no file changes without a need.
func (r *reconciler) turnOn(d tomlDoc, wt string, names []string, servers map[string]manifest.ServerConfig) map[string]bool {
	all := tomlDoc{owned: map[string]bool{}, on: map[string]bool{}}
	for _, id := range append(r.gatewayName(), names...) {
		all.on[id] = true
	}
	text, _ := parseCodex(all.render(r, wt, names, servers))
	with, now, on := text.serverHashes(nil), d.serverHashes(nil), onInCodex(r.m, r.slug)
	for id := range all.on {
		all.on[id] = now[id] == with[id] || on[id] && r.codex.turnsOff(id)
	}
	return all.on
}
