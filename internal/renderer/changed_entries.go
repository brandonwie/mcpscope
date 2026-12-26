package renderer

import (
	"os"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// ChangedEntries says for each config file of some agents which entries of MCPScope somebody changed
// after MCPScope wrote them, in the words of a refusal. They still lead to MCPScope, so they go away
// with their agent, and the changes in them too.
func ChangedEntries(m *manifest.Manifest, slug string, agents []string, opts Options) (map[string]string, error) {
	r := lookAt(m, slug, opts)
	if _, _, err := r.loadReceipts(); err != nil {
		return nil, err
	}
	names := map[string][]string{} // Claude Code keeps the entries of many folders in one file
	for _, key := range sortedKeys(r.files) {
		rec := r.files[key]
		if !slices.Contains(agents, rec.Vendor) || r.foreign(key, rec) {
			continue
		}
		path, _, _ := rec.split(key)
		path = realFile(path) // as the report names it
		text, _ := os.ReadFile(path)
		file := sharedJSON{vendor: rec.Vendor, wt: rec.folder(key), key: key}
		for name, now := range rec.entries(key) {
			if pointsHere(m, name, now.value) && r.author(file, rec, text, name, now) == changed {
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
	noted  bool // see tomlDoc.noted
	hashes []string
}

// entries reads the servers in the file of a receipt. There are none when MCPScope cannot read it.
func (rec receipt) entries(key string) map[string]fileEntry {
	path, dir, _ := rec.split(key)
	text, _ := os.ReadFile(path)
	found := map[string]fileEntry{}
	if rec.Vendor == "codex" {
		doc, err := parseCodex(string(text))
		if err != nil {
			return nil
		}
		for name, text := range doc.entries() { // the answers of the user go away with an entry, so they count here
			tables, _ := scanner.Entries("codex", []byte(text)) // without an address it is not MCPScope's
			found[name] = fileEntry{tables[name], doc.noted(name), []string{digest([]byte(strings.TrimSpace(text)))}}
		}
		return found
	}
	doc, err := ParseJSON(text)
	if err != nil {
		return nil
	}
	_, entries, _ := doc.Entries(rec.object(dir)...)
	for name, raw := range entries {
		found[name] = jsonEntry(raw)
	}
	return found
}

func jsonEntry(raw []byte) fileEntry {
	value := decodeEntry(raw)
	return fileEntry{value, false, []string{entryHash(value), digest(encode(value))}}
}
