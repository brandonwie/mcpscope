package audit

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/toml"
)

// The answers of CodexTrust.In. Commands show them in their JSON.
const (
	Trusted    = "trusted"
	NotTrusted = "not_trusted" // nobody has answered yet
	Refused    = "refused"     // a person said no
	Unknown    = "unknown"     // Codex has no settings here, or MCPScope cannot read them
)

// CodexTrust is what the global settings of Codex say about folders. Codex ignores the settings in a
// folder that it does not trust. It is nil when MCPScope cannot read them.
type CodexTrust struct {
	levels  map[string]string
	itself  bool                  // Codex trusts a folder without a level by itself, as soon as a chat starts there
	servers renderer.CodexServers // what the person has there for servers
	names   map[string]string     // the answers of onDisk
}

// CodexSettings returns the path of the global settings of Codex.
func CodexSettings() string {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".codex")
	}
	return filepath.Join(dir, "config.toml")
}

// LoadCodexTrust reads the global settings of Codex for those who need no reason when that fails.
func LoadCodexTrust() *CodexTrust {
	raw, err := os.ReadFile(CodexSettings())
	if err != nil {
		return nil
	}
	trust, _ := ReadCodexTrust(string(raw))
	return trust
}

// ReadCodexTrust reads the levels from the global settings of Codex.
func ReadCodexTrust(settings string) (*CodexTrust, error) {
	doc, err := toml.Parse(settings)
	if err != nil {
		return nil, err
	}
	// Codex does not ask a person who lets it change files in every folder. A profile of permissions
	// with a name of its own can allow that too, so MCPScope says nothing then.
	sandbox, permissions := doc["sandbox_mode"], doc["default_permissions"]
	trust := &CodexTrust{levels: map[string]string{}, servers: renderer.CodexServersIn(doc), names: map[string]string{}}
	trust.itself = sandbox == "workspace-write" || sandbox == "danger-full-access" || permissions != nil && permissions != ":read-only"
	projects, _ := doc["projects"].(map[string]any)
	for dir, entry := range projects {
		project, _ := entry.(map[string]any)
		trust.levels[dir], _ = project["trust_level"].(string)
	}
	return trust, nil
}

// In says whether Codex uses the settings in a folder.
func (t *CodexTrust) In(dir string) string {
	if t == nil {
		return Unknown
	}
	switch level := t.levels[t.FolderOf(dir)]; {
	case level == "trusted", level == "" && t.itself:
		return Trusted
	case level == "untrusted":
		return Refused
	}
	return NotTrusted
}

// Of is In for a connected repository. It is empty when MCPScope gives Codex nothing there.
func (t *CodexTrust) Of(repo manifest.RepoConfig) string {
	if !slices.Contains(repo.Vendors, "codex") {
		return ""
	}
	dir, err := manifest.ExpandHome(repo.Path)
	if err != nil {
		return Unknown
	}
	return t.In(dir)
}

// Servers returns what the same settings have for servers. A folder that Codex does not trust hides what they
// do to the ones of MCPScope there.
func (t *CodexTrust) Servers() renderer.CodexServers {
	if t == nil {
		return nil
	}
	return t.servers
}

// Level returns the word that the settings have for a folder with exactly this name, or "".
func (t *CodexTrust) Level(folder string) string {
	if t == nil {
		return ""
	}
	return t.levels[folder]
}

// FolderOf returns the folder whose level counts for dir, with the name that Codex looks for. A linked
// worktree follows its repository unless it has a level of its own: see codexRoot.
func (t *CodexTrust) FolderOf(dir string) string {
	dir = t.onDisk(dir)
	if place, err := gitrepo.Locate(dir); t.levels[dir] == "" && err == nil {
		return t.onDisk(codexRoot(place.Top))
	}
	return dir
}

// onDisk returns the path of a folder without links, and with the letters that it has on the disk: on a
// Mac, ~/DEV/Web-App is ~/dev/web-app. It reads every folder on the way, so it keeps the answer: status asks
// more than once for each repository.
func (t *CodexTrust) onDisk(dir string) string {
	if path := t.names[dir]; path != "" {
		return path
	}
	asked := dir
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	path := "/"
	for _, name := range strings.Split(strings.Trim(dir, "/"), "/") {
		entries, _ := os.ReadDir(path) // where it cannot look, the name stays
		if !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == name }) {
			for _, e := range entries {
				if e.IsDir() && sameFolder(filepath.Join(path, e.Name()), filepath.Join(path, name)) {
					name = e.Name()
				}
			}
		}
		path = filepath.Join(path, name)
	}
	t.names[asked] = path
	return path
}
