package renderer

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// ChangedEntries says for each config file of some agents what is not as MCPScope wrote it and still goes away
// with its agent, in the words of a refusal. That is every entry that leads to MCPScope, whatever somebody made of it,
// what Codex saved below one, which can also be a plain command, and what somebody wrote around the entries into what
// MCPScope made. An entry whose server is gone from the settings counts too, because MCPScope cannot write it again.
func ChangedEntries(m *manifest.Manifest, slug string, agents []string, opts Options) (map[string]string, error) {
	r := lookAt(m, slug, opts)
	if _, _, err := r.loadReceipts(); err != nil {
		return nil, err
	}
	reasons := map[string]string{}
	names, written := map[string][]string{}, map[string][]string{} // Claude Code keeps the entries of many folders in one file
	for _, key := range sortedKeys(r.files) {
		rec := r.files[key]
		if !slices.Contains(agents, rec.Vendor) || r.foreign(key, rec) {
			continue
		}
		path, _, _ := rec.split(key)
		path = realFile(path) // as the report names it
		text, _ := os.ReadFile(path)
		file := sharedJSON{vendor: rec.Vendor, wt: rec.folder(key), key: key}
		leaves := r.codexLoses(file, rec, text)
		for name, now := range rec.entries(key) {
			if r.author(file, rec, text, name, now) == ours {
				written[path] = append(written[path], name)
			} else if leaves[name] || leadsHere(now.value) {
				names[path] = append(names[path], name)
			}
		}
		if what := changedAround(rec.Vendor, path, text); what != "" {
			reasons[path] = "somebody changed the " + what + " after MCPScope wrote it"
		}
	}
	for path, list := range written {
		slices.Sort(list)
		if note := r.lostNote(slices.Compact(list)); note != "" {
			reasons[path] = sentence(note, reasons[path])
		}
	}
	for path, list := range names {
		slices.Sort(list)
		reasons[path] = sentence(changedReason(slices.Compact(list)), reasons[path])
	}
	return reasons, nil
}

// codexLoses returns the servers that a Codex config loses when it is cleaned.
func (r *reconciler) codexLoses(file sharedJSON, rec receipt, text []byte) map[string]bool {
	doc, err := parseCodex(string(text))
	if rec.Vendor != "codex" || err != nil {
		return nil
	}
	out := *r
	out.clean = true
	out.claimTables(&doc, rec, file)
	maps.Copy(doc.owned, out.lateAnswers(doc, rec))
	return doc.owned
}

// GeneratedField reports whether a repository file's top-level value is one
// MCPScope puts there itself. Other comments and plugin metadata belong to the owner.
func GeneratedField(v, path, key, text string, file []byte) bool {
	if filepath.Base(path) == "plugin.json" {
		return marked(v, path, file) && changedAround(v, path, file) == ""
	}
	var value string
	if json.Unmarshal([]byte(text), &value) != nil {
		return false
	}
	return key == "_comment" && slices.Contains(ownNotes, value) ||
		key == "$schema" && value == "https://opencode.ai/config.json"
}

// changedAround names what somebody changed in a JSON file that MCPScope made, and what goes away with the entries: the
// comment, or the whole file that names the plugin of Antigravity. A render keeps both as they are.
func changedAround(v, path string, text []byte) string {
	if v == "codex" || v == "opencode" || !marked(v, path, text) {
		return ""
	}
	var is map[string]any
	_ = json.Unmarshal(scanner.WithoutMark(text), &is) // marked could read it
	if filepath.Base(path) == "plugin.json" {
		if delete(is, "version"); len(is) > 2 { // version 0.2 had another one, and marked knows the rest
			return "file"
		}
		return ""
	}
	if comment, _ := is["_comment"].(string); !slices.Contains(ownNotes, comment) {
		return "comment"
	}
	return ""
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
