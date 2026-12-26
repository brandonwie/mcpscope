package renderer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// earlierHeader puts the folder as it is into each config file and its receipt, as every version up to 0.4.0 did.
func (r *sharedRepo) earlierHeader() {
	r.t.Helper()
	for _, rel := range r.configs {
		r.write(rel, strings.ReplaceAll(r.read(rel), manifest.InHeader(r.dir), r.dir))
	}
	r.receipts(func(files map[string]any) {
		for _, rel := range r.configs {
			path := filepath.Join(r.dir, rel)
			rec := files[path].(map[string]any)
			rec["sha256"] = digest([]byte(r.read(rel)))
			for name, value := range r.entriesIn(path) {
				rec["server_hashes"].(map[string]any)[name] = entryHash(value)
			}
		}
	})
}

// entriesIn returns the servers of one config file.
func (r *sharedRepo) entriesIn(path string) map[string]any {
	r.t.Helper()
	if strings.HasSuffix(path, ".toml") {
		doc, err := parseCodex(r.read(strings.TrimPrefix(path, r.dir)))
		r.must(err)
		return map[string]any{"mcpscope": doc.table("mcpscope")}
	}
	doc := readJSON(r.t, path)
	if servers, ok := doc["mcpServers"].(map[string]any); ok {
		return servers
	}
	return doc["mcp"].(map[string]any)["servers"].(map[string]any)
}

// Node and Bun refuse Korean letters in a header, so Claude Code and OpenCode could not reach MCPScope from such a folder.
// Files with the header of an earlier version get the new one without a question.
func TestTheHeaderInAFolderWithKoreanLetters(t *testing.T) {
	for _, folder := range []string{"작업/web-app", "Café/web app ", "100%/web%20app"} {
		for _, before := range []string{"no files", "the files of 0.4.0", "the files of 0.4.0 without a receipt"} {
			t.Run(folder+" with "+before, func(t *testing.T) {
				r := newSharedRepo(t)
				r.moveTo(folder)
				if before != "no files" {
					r.render(Options{})
					r.earlierHeader()
				}
				if strings.HasSuffix(before, "without a receipt") {
					r.receipts(func(files map[string]any) { clear(files) })
				}
				r.render(Options{})
				for _, rel := range r.configs {
					entry := r.entriesIn(filepath.Join(r.dir, rel))["mcpscope"].(map[string]any)
					value, _ := entry["headers"].(map[string]any)["X-MCPScope-Worktree"].(string)
					if value != manifest.InHeader(r.dir) || manifest.HeaderFolders(value)[0] != r.dir {
						t.Errorf("%s: %q", rel, value)
					}
				}
				if rep := r.render(Options{CheckOnly: true}); rep.Drifted {
					t.Errorf("%+v", rep)
				}
			})
		}
	}
}
