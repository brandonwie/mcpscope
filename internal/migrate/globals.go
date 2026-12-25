package migrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// The global config of an agent, such as ~/.claude.json, is a big file that the agent and its
// owner change all day. So MCPScope never puts an old copy of it back. It takes single servers
// out of the file as it is now, or puts them in.

// EntryRef names one server in the global config of an agent.
type EntryRef struct {
	Object []string `json:"object"` // the keys that lead to its group, such as ["mcpServers"]
	Name   string   `json:"name"`
	SHA256 string   `json:"sha256"` // of the entry
}

func (e EntryRef) key() string { return strings.Join(append(slices.Clone(e.Object), e.Name), "\x00") }

// globalEntry is a server with its text.
type globalEntry struct {
	EntryRef
	text string
}

// globalConfig is the text of a global agent config, seen as groups of servers. The files in a
// repository have the same form.
type globalConfig struct {
	doc  *renderer.JSONDoc // nil for Codex, which has TOML
	toml string
}

func parseGlobal(path string, raw []byte) (*globalConfig, error) {
	if filepath.Ext(path) == ".toml" {
		_, err := renderer.CodexServerEntries(string(raw))
		return &globalConfig{toml: string(raw)}, err
	}
	doc, err := renderer.ParseJSON(raw)
	return &globalConfig{doc: doc}, err
}

func (g *globalConfig) bytes() []byte {
	if g.doc == nil {
		return []byte(g.toml)
	}
	return g.doc.Bytes()
}

// entries lists all servers in the order of the file.
func (g *globalConfig) entries() []globalEntry {
	var out []globalEntry
	if g.doc == nil {
		tables, _ := renderer.CodexServerEntries(g.toml)
		for _, name := range sortedKeys(tables) {
			sum := digest([]byte(strings.TrimSpace(tables[name])))
			out = append(out, globalEntry{EntryRef{[]string{"mcp_servers"}, name, sum}, tables[name]})
		}
		return out
	}
	add := func(doc *renderer.JSONDoc, object []string, below ...string) {
		names, values, _ := doc.Entries(below...)
		for _, name := range names {
			var text bytes.Buffer
			_ = json.Compact(&text, values[name])
			out = append(out, globalEntry{EntryRef{object, name, digest(text.Bytes())}, string(values[name])})
		}
	}
	add(g.doc, []string{"mcpServers"}, "mcpServers")
	add(g.doc, []string{"servers"}, "servers")
	add(g.doc, []string{"mcp", "servers"}, "mcp", "servers") // OpenCode, in a repository
	folders, settings, _ := g.doc.Entries("projects")        // Claude Code's own entries for a folder
	for _, dir := range folders {
		if doc, err := renderer.ParseJSON(settings[dir]); err == nil {
			add(doc, []string{"projects", dir, "mcpServers"}, "mcpServers")
		}
	}
	return out
}

func (g *globalConfig) byKey() map[string]globalEntry {
	out := map[string]globalEntry{}
	for _, e := range g.entries() {
		out[e.key()] = e
	}
	return out
}

func (g *globalConfig) drop(e EntryRef) error {
	if g.doc != nil {
		g.doc.Drop(e.Object, e.Name)
		return nil
	}
	text, err := renderer.RemoveCodexServers(g.toml, map[string]bool{e.Name: true})
	if err == nil {
		g.toml = text
	}
	return err
}

// put adds an entry that is not there, behind those that came before it in the order.
func (g *globalConfig) put(e globalEntry, order []string) error {
	if g.doc != nil {
		_, err := g.doc.Set(e.Object, e.Name, json.RawMessage(e.text), order...)
		return err
	}
	text, err := renderer.AddCodexServers(g.toml, map[string]string{e.Name: e.text})
	if err == nil {
		g.toml = text
	}
	return err
}

// same reports whether two configs say the same, whatever their layout is.
func (g *globalConfig) same(o *globalConfig) bool {
	if g.doc == nil || o.doc == nil {
		return g.toml == o.toml
	}
	return reflect.DeepEqual(decodeJSON(g.doc.Bytes()), decodeJSON(o.doc.Bytes()))
}

func decodeJSON(raw []byte) (value any) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&value)
	return value
}

// compareGlobals returns the servers that are only in the first text, or different there, and
// those that are only in the second one. A text that is not a config has none.
func compareGlobals(path string, before, after []byte) (removed, added []globalEntry) {
	old, errOld := parseGlobal(path, before)
	now, errNow := parseGlobal(path, after)
	if errOld != nil || errNow != nil {
		return nil, nil
	}
	missing := func(from, in *globalConfig) (out []globalEntry) {
		there := in.byKey()
		for _, e := range from.entries() {
			if there[e.key()].SHA256 != e.SHA256 {
				out = append(out, e)
			}
		}
		return out
	}
	return missing(old, now), missing(now, old)
}

// refsOf returns the entries without their text.
func refsOf(entries []globalEntry) (refs []EntryRef) {
	for _, e := range entries {
		refs = append(refs, e.EntryRef)
	}
	return refs
}

// server describes an entry. It has no transport when the entry is not a server.
func (e globalEntry) server() (s scanner.DiscoveredServer) {
	value := any(nil)
	if len(e.Object) == 1 && e.Object[0] == "mcp_servers" {
		if tables, err := scanner.Entries("codex", []byte(e.text)); err == nil {
			value = tables[e.Name]
		}
	} else {
		value = decodeJSON([]byte(e.text))
	}
	if found := scanner.ExtractJSONServerMap(map[string]any{e.Name: value}); len(found) == 1 {
		return found[0]
	}
	return s
}

// leadsToMCPScope reports whether MCPScope wrote an entry. It writes only into Claude Code's own
// entry for a folder.
func (e globalEntry) leadsToMCPScope() bool { return len(e.Object) > 1 && e.server().AlreadyBrokered }

// takeBack returns the text of a global config without a change that MCPScope made: servers that
// went out come back, and servers that came in go away. All other changes since then stay. notes
// has a sentence for each server that it left alone. saved is nil when there was no file, and then
// the text is nil too when nothing else is in it.
func takeBack(path string, saved, now []byte, removed, added []EntryRef) (text []byte, notes []string, err error) {
	old, err := parseGlobal(path, saved)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: the one in the backup is %w", errNoGlobal, err)
	}
	g, err := parseGlobal(path, now)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: it is %w", errNoGlobal, err)
	}
	was, is := old.byKey(), g.byKey()
	if replayed(path, saved, removed, added, is).same(g) {
		return saved, nil, nil // nothing else changed since then, so even the layout comes back
	}
	for _, e := range added {
		there, ok := is[e.key()]
		if ok && there.SHA256 != e.SHA256 {
			notes = append(notes, fmt.Sprintf("%s in %s changed since then, so it stays.", e.Name, renderer.Tilde(path)))
		} else if ok {
			if err := g.drop(e); err != nil {
				return nil, nil, err
			}
			delete(is, e.key())
		}
	}
	order := map[string][]string{}
	for _, e := range old.entries() {
		group := strings.Join(e.Object, "\x00")
		order[group] = append(order[group], e.Name)
	}
	for _, e := range removed {
		saved, ok := was[e.key()]
		there, back := is[e.key()]
		if back && there.SHA256 != saved.SHA256 {
			notes = append(notes, fmt.Sprintf("%s is in %s again, so that entry stays as it is now.", e.Name, renderer.Tilde(path)))
		} else if ok && !back {
			if err := g.put(saved, order[strings.Join(e.Object, "\x00")]); err != nil {
				return nil, nil, err
			}
		}
	}
	if saved == nil && g.empty() {
		return nil, notes, nil
	}
	return g.bytes(), notes, nil
}

// empty reports whether nothing is in a config but the groups around its servers.
func (g *globalConfig) empty() bool {
	if g.doc == nil {
		return strings.TrimSpace(g.toml) == ""
	}
	return emptyGroup(decodeJSON(g.doc.Bytes()))
}

func emptyGroup(value any) bool {
	members, group := value.(map[string]any)
	for _, member := range members {
		group = group && emptyGroup(member)
	}
	return group
}

// replayed makes the change once more in the saved text.
func replayed(path string, saved []byte, removed, added []EntryRef, now map[string]globalEntry) *globalConfig {
	g, _ := parseGlobal(path, saved)
	for _, e := range removed {
		_ = g.drop(e)
	}
	for _, e := range added {
		if there, ok := now[e.key()]; ok {
			_ = g.put(there, nil)
		}
	}
	return g
}

// errNoGlobal reports a global config that is gone, or that MCPScope cannot edit.
var errNoGlobal = errors.New("the file cannot be changed")

// editGlobal changes the servers in a global config that is there.
func editGlobal(path string, edit func(now []byte) ([]byte, error)) error {
	return editFile(path, 0, func(now []byte) ([]byte, error) {
		if now == nil {
			return nil, fmt.Errorf("%w: it is gone", errNoGlobal)
		}
		return edit(now)
	})
}

// editFile changes a config file in one write. The agent can write the file at the same time, and then
// the edit starts again from the new text. The text is nil without a file: edit can make one, which gets
// the given mode, and it can take one away.
func editFile(path string, mode os.FileMode, edit func(now []byte) ([]byte, error)) error {
	for try := 1; ; try++ {
		target := realPath(path) // a write must not replace a link of the owner
		file, now, err := describe(target)
		if err != nil {
			return err
		}
		if file.EntryType == "file" {
			mode = os.FileMode(file.Mode)
		} else if file.EntryType != "absent" {
			return fmt.Errorf("%w: a folder is in its place", errNoGlobal)
		}
		next, err := edit(now)
		if err != nil || bytes.Equal(now, next) && (now == nil) == (next == nil) {
			return err
		}
		if err = replaceFile(target, now, next, mode); !errors.Is(err, renderer.ErrFileChanged) || try == renderer.FileTries {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func replaceFile(path string, now, next []byte, mode os.FileMode) error {
	if renderer.HasToken(next) {
		mode = 0o600 // only the owner may read it
	}
	if next != nil {
		return renderer.ReplaceFile(path, now, next, mode)
	}
	if last, err := readFile(path); err != nil || !bytes.Equal(last, now) {
		return errors.Join(err, renderer.ErrFileChanged)
	}
	return os.Remove(path)
}

// WriteGlobalConfigVerified writes a global config whose text is still old. It verifies that the resolved
// symlink referent has not swapped since snapshotting and preserves the referent's original file mode.
func WriteGlobalConfigVerified(path, expectedTarget string, mode os.FileMode, old, raw []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if expectedTarget != "" && target != expectedTarget {
		return fmt.Errorf("global config target changed during apply (%s -> %s)", expectedTarget, target)
	}
	if mode == 0 {
		mode = 0600
	}
	return renderer.ReplaceFile(target, old, raw, mode)
}
