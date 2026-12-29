package renderer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// PersonalFiles lists the user's settings, never Cursor, VS Code, copies made
// by client launchers, or the settings of T3 Code itself. Resolve aliases
// before deduplication. A named profile can live outside the home folder.
func PersonalFiles(agent string) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var paths []string
	add := func(path string) {
		if !filepath.IsAbs(path) {
			return
		}
		real, _ := ResolveTarget(path)
		if !slices.ContainsFunc(paths, func(p string) bool { other, _ := ResolveTarget(p); return other == real && real != "" }) {
			paths = append(paths, path)
		}
	}
	exists := func(path string) bool { _, err := os.Stat(path); return err == nil }
	switch agent {
	case "claude":
		add(filepath.Join(home, ".claude.json"))
		profile := func(dir string, explicit bool) {
			if !filepath.IsAbs(dir) || dir == home {
				return
			}
			p := filepath.Join(dir, ".claude.json")
			if old := filepath.Join(dir, ".config.json"); exists(old) {
				p = old
			}
			if explicit || exists(p) {
				add(p)
			}
		}
		profile(filepath.Join(home, ".claude"), false)
		profile(os.Getenv("CLAUDE_CONFIG_DIR"), true)
		for _, root := range []string{"Library/Application Support/orca", ".orca"} {
			path := filepath.Join(home, root, "claude-profiles")
			entries, _ := os.ReadDir(path)
			for _, e := range entries {
				profile(filepath.Join(path, e.Name(), "home"), false)
			}
		}
	case "codex":
		add(filepath.Join(home, ".codex", "config.toml"))
		if dir := os.Getenv("CODEX_HOME"); filepath.IsAbs(dir) && dir != os.DevNull && !strings.Contains(dir, "/codex-accounts/") && !strings.Contains(dir, "/codex-runtime-home/") {
			add(filepath.Join(dir, "config.toml"))
		}
	case "agy":
		add(filepath.Join(home, ".gemini", "config", "mcp_config.json"))
	case "opencode":
		dir := os.Getenv("OPENCODE_CONFIG_DIR")
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "opencode")
		}
		usual := filepath.Join(home, ".config", "opencode")
		if !filepath.IsAbs(dir) || exists(usual) {
			add(filepath.Join(usual, "opencode.json"))
		}
		if filepath.IsAbs(dir) {
			add(filepath.Join(dir, "opencode.json"))
		}
	}
	return paths
}

// GlobalAgents suggests only agents already in use. An explicit list from the
// review wins, including on a machine with no repositories yet.
func GlobalAgents(m *manifest.Manifest, name string) []string {
	return SuggestedGlobalAgents(m, name, AgentsInUse(m))
}

// AgentsInUse probes each personal location just once per catalog refresh.
func AgentsInUse(m *manifest.Manifest) []string {
	var agents []string
	for _, a := range Agents {
		inUse := false
		for _, r := range m.Repos {
			if slices.Contains(r.Vendors, a) {
				inUse = true
				break
			}
		}
		if !inUse {
			for _, p := range PersonalFiles(a) {
				if _, err := os.Stat(p); err == nil {
					inUse = true
					break
				}
			}
		}
		if inUse {
			agents = append(agents, a)
		}
	}
	return agents
}

func SuggestedGlobalAgents(m *manifest.Manifest, name string, inUse []string) []string {
	if row := m.Global.Servers[name]; len(row.Agents) > 0 {
		inUse = row.Agents
	}
	agents := slices.DeleteFunc(append([]string{}, inUse...), func(a string) bool { return !m.Servers[name].AllowsVendor(a) })
	if len(agents) == 0 {
		for _, a := range Agents {
			if m.Servers[name].AllowsVendor(a) {
				agents = append(agents, a)
			}
		}
	}
	return agents
}
