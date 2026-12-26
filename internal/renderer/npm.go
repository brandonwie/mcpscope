package renderer

import (
	"fmt"
	"path/filepath"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// Published says that npm publish would put the access token into a package that everybody can load, and gives the way
// out. MCPScope hides its files only from Git. Both are "" for a folder where that cannot happen: see
// gitrepo.PackageWith.
func Published(m *manifest.Manifest, slug string, opts Options) (note, repair string) {
	r := lookAt(m, slug, opts)
	if r.root == "" {
		return "", ""
	}
	token := r.accessToken()
	var files []string
	for _, v := range Agents {
		if r.hasInside(filepath.Join(r.root, agentFiles[v][0]), token) {
			files = append(files, agentFiles[v][0])
		}
	}
	p := gitrepo.PackageWith(r.root, files...)
	if p == nil {
		return "", ""
	}
	note = fmt.Sprintf("npm publish in %s would put the access token of MCPScope into the package %s, in %s.", Tilde(r.root), p.Name, inWords(p.Files))
	if p.Rules == "package.json" {
		return note, `Take these files out of the list "files" in package.json.`
	}
	return note, "Hide them from npm with: " + hideCommand(r.root, p.Rules, p.Files...)
}
