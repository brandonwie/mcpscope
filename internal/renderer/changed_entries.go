package renderer

import (
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// ChangedEntries says for each config file of some agents which entries of MCPScope somebody changed
// after MCPScope wrote them, in the words of a refusal. They still lead to MCPScope, so they go away
// with their agent, and the changes in them too.
func ChangedEntries(m *manifest.Manifest, slug string, agents []string, opts Options) (map[string]string, error) {
	if opts.StateDir == "" {
		opts.StateDir = manifest.DefaultStateDir()
	}
	r := &reconciler{Options: opts, m: m, slug: slug, repo: m.Repos[slug]}
	if _, _, err := r.loadReceipts(); err != nil {
		return nil, err
	}
	names := map[string][]string{} // Claude Code keeps the entries of many folders in one file
	for _, key := range sortedKeys(r.files) {
		rec := r.files[key]
		if !slices.Contains(agents, rec.Vendor) {
			continue
		}
		path, _, _ := strings.Cut(key, "#")
		for name, now := range rec.entries(key) {
			hash, ours := rec.Servers[name]
			if ours && !slices.Contains(now.hashes, hash) && pointsHere(m, name, now.value) && !r.forAnother(name, now.value) {
				names[path] = append(names[path], name)
			}
		}
	}
	reasons := map[string]string{}
	for path, list := range names {
		slices.Sort(list)
		reasons[path] = changedReason(slices.Compact(list))
	}
	return reasons, nil
}

// fileEntry is an entry in a config file. An older version of MCPScope made another hash of the same
// entry.
type fileEntry struct {
	value  any
	hashes []string
}

// entries reads the servers in the file of a receipt. There are none when MCPScope cannot read it.
func (rec receipt) entries(key string) map[string]fileEntry {
	path, dir, settings := strings.Cut(key, "#")
	text, _ := os.ReadFile(path)
	found := map[string]fileEntry{}
	if rec.Vendor == "codex" {
		doc, err := parseCodex(string(text))
		if err != nil {
			return nil
		}
		for name, text := range doc.entries() { // the answers of the user go away with an entry, so they count here
			table, _ := CodexServerTables(text) // without an address it is not MCPScope's
			found[name] = fileEntry{table[name], []string{digest([]byte(strings.TrimSpace(text)))}}
		}
		return found
	}
	doc, err := ParseJSON(text)
	if err != nil {
		return nil
	}
	object := []string{"mcpServers"}
	if settings {
		object = []string{"projects", dir, "mcpServers"}
	} else if rec.Vendor == "opencode" {
		object = []string{"mcp", "servers"}
	}
	_, entries, _ := doc.Entries(object...)
	for name, raw := range entries {
		value := decodeEntry(raw)
		found[name] = fileEntry{value, []string{entryHash(value), digest(encode(value))}}
	}
	return found
}
