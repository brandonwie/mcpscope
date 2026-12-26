package renderer

import (
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// LeftBehind is a folder with entries of MCPScope that no connected repository has.
type LeftBehind struct {
	Slug   string // the name under which MCPScope remembers it
	Folder string
}

// FindLeftBehind compares what MCPScope wrote with the settings. They can lose a repository without a command of MCPScope,
// for example with a change by hand. Then nobody takes the entries out, and Git does not show them either. For a
// repository with worktrees it returns the main folder, because the rest follows it.
func FindLeftBehind(m *manifest.Manifest, opts Options) (left []LeftBehind) {
	var connected []string
	for slug := range m.Repos {
		if common := commonDir(lookAt(m, slug, opts).root); common != "" {
			connected = append(connected, common)
		}
	}
	find := finder(connected)
	entries, _ := os.ReadDir(manifest.ReceiptsDir(lookAt(m, "", opts).StateDir))
	for _, e := range entries {
		r := lookAt(m, strings.TrimSuffix(e.Name(), ".json"), opts)
		_, _, _ = r.loadReceipts() // a command that needs them says when nobody can read them
		for _, key := range sortedKeys(r.files) {
			rec := r.files[key]
			dir := rec.folder(key)
			if dir == "" || slices.ContainsFunc(left, func(l LeftBehind) bool { return l.Folder == dir }) {
				continue
			}
			_, _, settings := rec.split(key) // these have entries for other folders too
			if place, err := gitrepo.Locate(dir); err == nil && find(place.Common) == "" && (len(rec.fit(key)) > 0 || !settings && r.hasOwn(key)) {
				left = append(left, LeftBehind{r.slug, dir})
			}
		}
	}
	return slices.DeleteFunc(left, func(l LeftBehind) bool {
		place, _ := gitrepo.Locate(l.Folder)
		return place.Main != l.Folder && slices.ContainsFunc(left, func(other LeftBehind) bool { return other.Folder == place.Main })
	})
}
