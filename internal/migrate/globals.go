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

	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// The global config of an agent, such as ~/.claude.json, is a big file that the agent and its
// owner change all day. So MCPScope never puts an old copy of it back. It takes single servers
// out of the file as it is now, or puts them in. A restore treats the config files in a repository
// in the same way.

// configFile is a config file of an agent. A global one belongs to its agent, so only the servers in it
// count. In one of a repository all that a change can take away counts: also the other keys at the top, and
// the comments by which MCPScope and B3 know their own tables in the config of Codex.
type configFile struct {
	path  string
	whole bool
}

// config says how to read an item that is a config file.
func (item *BackedUpItem) config() configFile {
	return configFile{item.OriginalPath, item.Moved || item.Kind != "global_config" && item.Kind != lostServers}
}

// EntryRef names one entry in a config file.
type EntryRef struct {
	Object []string `json:"object"` // the keys that lead to its group, such as ["mcpServers"], or [] at the top
	Name   string   `json:"name"`
	SHA256 string   `json:"sha256"` // of the entry
}

func (e EntryRef) key() string { return strings.Join(append(slices.Clone(e.Object), e.Name), "\x00") }

// folder returns the folder that an entry in Claude Code's own settings is for, or "".
func (e EntryRef) folder() string {
	if len(e.Object) > 1 && e.Object[0] == "projects" {
		return e.Object[1]
	}
	return ""
}

func (e EntryRef) is(o EntryRef) bool { return e.key() == o.key() && e.SHA256 == o.SHA256 }

// takenEntries are the entries that a change took out of a config file, or put into it.
type takenEntries struct{ removed, added []EntryRef }

func (t takenEntries) any() bool { return len(t.removed)+len(t.added) > 0 }

// globalEntry is an entry with its text.
type globalEntry struct {
	EntryRef
	text string
}

// is reports whether a backup means this entry. Those of the preview of 0.4 have a digest that counts the order of the keys.
func (e globalEntry) is(saved EntryRef) bool {
	var compact bytes.Buffer
	return e.EntryRef.is(saved) || e.key() == saved.key() && json.Compact(&compact, []byte(e.text)) == nil && digest(compact.Bytes()) == saved.SHA256
}

// globalConfig is the text of a config file, seen as groups of entries.
type globalConfig struct {
	doc    *renderer.JSONDoc // nil for Codex, which has TOML
	toml   string            // without the marks
	marks  string            // see renderer.CodexMarks
	atRoot bool              // the entries at the top count
}

func parseGlobal(path string, raw []byte) (*globalConfig, error) {
	return configFile{path: path}.parse(raw)
}

func (f configFile) parse(raw []byte) (g *globalConfig, err error) {
	g = &globalConfig{atRoot: f.whole}
	if filepath.Ext(f.path) != ".toml" {
		g.doc, err = renderer.ParseJSON(raw)
		return g, err
	}
	if g.toml = string(raw); f.whole {
		g.marks, g.toml = renderer.CodexMarks(g.toml)
	}
	_, err = renderer.CodexServerEntries(g.toml)
	return g, err
}

func (g *globalConfig) bytes() []byte {
	if g.doc == nil {
		if rest, bom := strings.CutPrefix(g.toml, scanner.ByteOrderMark); bom {
			return []byte(scanner.ByteOrderMark + g.marks + rest)
		}
		return []byte(g.marks + g.toml)
	}
	return g.doc.Bytes()
}

// serverGroups are the keys at the top of a JSON config that hold servers.
var serverGroups = []string{"mcpServers", "servers", "mcp", "projects"}

// entries lists all entries in the order of the file.
func (g *globalConfig) entries() []globalEntry {
	var out []globalEntry
	if g.doc == nil {
		if g.marks != "" {
			out = append(out, globalEntry{EntryRef{[]string{}, "the comment of the tool that writes it", digest([]byte(g.marks))}, g.marks})
		}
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
			if len(object) == 0 && slices.Contains(serverGroups, name) || slices.Equal(object, []string{"mcp"}) && !scanner.OpenCodeServer(name) {
				continue
			}
			out = append(out, globalEntry{EntryRef{object, name, entrySum(values[name])}, string(values[name])})
		}
	}
	if g.atRoot {
		add(g.doc, []string{})
	}
	add(g.doc, []string{"mcpServers"}, "mcpServers")
	add(g.doc, []string{"servers"}, "servers")
	add(g.doc, []string{"mcp"}, "mcp") // OpenCode, in a repository: see scanner.OpenCodeServer
	add(g.doc, []string{"mcp", "servers"}, "mcp", "servers")
	folders, settings, _ := g.doc.Entries("projects") // Claude Code's own entries for a folder
	for _, dir := range folders {
		if doc, err := renderer.ParseJSON(settings[dir]); err == nil {
			add(doc, []string{"projects", dir, "mcpServers"}, "mcpServers")
		}
	}
	return out
}

// entrySum is the digest of what an entry in JSON says. Its layout and the order of its keys say nothing: version
// 0.3 gave the entries of the owner new ones.
func entrySum(text []byte) string {
	var said bytes.Buffer
	enc := json.NewEncoder(&said)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(decodeJSON(text))
	return digest(bytes.TrimSpace(said.Bytes()))
}

func (g *globalConfig) byKey() map[string]globalEntry {
	out := map[string]globalEntry{}
	for _, e := range g.entries() {
		out[e.key()] = e
	}
	return out
}

// twice reports whether an entry of a JSON config is there more than once: see renderer.JSONDoc.
func (g *globalConfig) twice(e EntryRef) bool {
	return g.doc != nil && slices.Contains(g.doc.Twice(e.Object...), e.Name)
}

// covers reports whether an entry is in a JSON config above another one with its name. Its agent does not use it, but it
// belongs to the owner.
func (g *globalConfig) covers(e EntryRef) bool {
	if g.doc == nil {
		return false
	}
	doc := *g.doc
	for doc.Drop(e.Object, e.Name) {
		if _, values, _ := doc.Entries(e.Object...); values[e.Name] != nil && (globalEntry{EntryRef{e.Object, e.Name, entrySum(values[e.Name])}, string(values[e.Name])}).is(e) {
			return true
		}
	}
	return false
}

// drop takes an entry out. When there is another one with its name, that one stays.
func (g *globalConfig) drop(e EntryRef) error {
	if g.doc != nil {
		g.doc.Drop(e.Object, e.Name)
		return nil
	}
	if len(e.Object) == 0 {
		g.marks = ""
		return nil
	}
	text, err := renderer.RemoveCodexServers(g.toml, map[string]bool{e.Name: true})
	if err == nil {
		g.toml = text
	}
	return err
}

// dropGroups takes out the empty groups that came with an entry, because an old text does not have them.
func (g *globalConfig) dropGroups(e EntryRef, old *globalConfig) {
	if g.doc != nil {
		doc := *old.doc
		made, _ := doc.Set(e.Object, e.Name, nil)
		g.doc.DropEmpty(e.Object, made)
	}
}

// put adds an entry that is not there, behind those that came before it in the order.
func (g *globalConfig) put(e globalEntry, order []string) error {
	if g.doc != nil {
		_, err := g.doc.Set(e.Object, e.Name, json.RawMessage(e.text), order...)
		return err
	}
	if len(e.Object) == 0 {
		g.marks = e.text
		return nil
	}
	text, err := renderer.AddCodexServers(g.toml, map[string]string{e.Name: e.text})
	if err == nil {
		g.toml = text
	}
	return err
}

// same reports whether two configs say the same, whatever their layout is, and apart from the empty groups that a
// change can leave.
func (g *globalConfig) same(o *globalConfig, taken takenEntries) bool {
	if g.doc == nil || o.doc == nil {
		return g.marks == o.marks && strings.TrimSpace(g.toml) == strings.TrimSpace(o.toml)
	}
	says, words := g.content(taken)
	other, count := o.content(taken)
	return words == count && reflect.DeepEqual(says, other)
}

// empty reports whether nothing is in a config but the empty groups that a change can leave.
func (g *globalConfig) empty(taken takenEntries) bool {
	if g.doc == nil {
		return g.marks == "" && strings.TrimSpace(g.toml) == ""
	}
	_, words := g.content(taken)
	return words == len("{}")
}

// content returns what a JSON config says, and in how many words: a name that is there twice says nothing new, but it is
// not from the change. An empty group says something too, except where the entries of the change are, or were.
func (g *globalConfig) content(taken takenEntries) (says any, words int) {
	doc := *g.doc
	for _, e := range slices.Concat(taken.removed, taken.added) {
		doc.DropEmpty(e.Object, len(e.Object))
	}
	for dec := json.NewDecoder(bytes.NewReader(doc.Bytes())); ; words++ {
		if _, err := dec.Token(); err != nil {
			return decodeJSON(doc.Bytes()), words
		}
	}
}

func decodeJSON(raw []byte) (value any) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&value)
	return value
}

// compare returns the entries that are only in the first text, or different there, and those that are
// only in the second one. It is not ok when one of the texts is not a config.
func (f configFile) compare(before, after []byte) (removed, added []globalEntry, ok bool) {
	old, errOld := f.parse(before)
	now, errNow := f.parse(after)
	if errOld != nil || errNow != nil {
		return nil, nil, false
	}
	return old.without(now.byKey()), now.without(old.byKey()), true
}

// hasAll reports whether a text has all entries of a saved one.
func (f configFile) hasAll(saved, now []byte) bool {
	missing, _, ok := f.compare(saved, now)
	return ok && len(missing) == 0
}

// without returns the entries that others do not have, or that are different there.
func (g *globalConfig) without(others map[string]globalEntry) (out []globalEntry) {
	for _, e := range g.entries() {
		if others[e.key()].SHA256 != e.SHA256 {
			out = append(out, e)
		}
	}
	return out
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

// takeBack returns the text of a config file without a change that MCPScope made: entries that went
// out come back, and entries that came in go away. All other changes since then stay. notes has a
// sentence for each entry that it left alone. saved is nil when there was no file, and then the text
// is nil too when nothing else is in it.
func (f configFile) takeBack(saved, now []byte, taken takenEntries) (text []byte, notes []string, err error) {
	old, err := f.parse(saved)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: the one in the backup is %w", errNoGlobal, err)
	}
	g, err := f.parse(now)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: it is %w", errNoGlobal, err)
	}
	was, is := old.byKey(), g.byKey()
	removed := slices.DeleteFunc(slices.Clone(taken.removed), func(e EntryRef) bool {
		return is[e.key()].SHA256 == was[e.key()].SHA256 // it is there already, or nowhere
	})
	if f.replayed(saved, takenEntries{removed, taken.added}, is).same(g, taken) {
		return saved, nil, nil // nothing else changed since then, so even the layout comes back
	}
	for _, e := range taken.added {
		there, ok := is[e.key()]
		switch _, had := was[e.key()]; {
		case !ok, old.covers(e): // it only looks as if it came, because the change took out the one below it
		case !there.is(e) && g.twice(e):
			notes = append(notes, fmt.Sprintf("%s: %s.", renderer.Tilde(f.path), renderer.TwiceReason([]string{e.Name})))
		case !there.is(e) && had: // the next loop says it
		case !there.is(e):
			notes = append(notes, fmt.Sprintf("%s in %s changed since then, so it stays.", e.Name, renderer.Tilde(f.path)))
		default:
			if err := g.drop(e); err != nil {
				return nil, nil, err
			}
			g.dropGroups(e, old)
			is = g.byKey() // its owner can have another one with this name
		}
	}
	order := map[string][]string{}
	for _, e := range old.entries() {
		group := strings.Join(e.Object, "\x00")
		order[group] = append(order[group], e.Name)
	}
	if old.doc != nil {
		order[""], _, _ = old.doc.Entries() // with the groups
	}
	for _, e := range removed {
		if _, back := is[e.key()]; back {
			notes = append(notes, fmt.Sprintf("%s is in %s again, so that entry stays as it is now.", e.Name, renderer.Tilde(f.path)))
		} else if err := g.put(was[e.key()], order[strings.Join(e.Object, "\x00")]); err != nil {
			return nil, nil, err
		}
	}
	if saved == nil && g.empty(taken) {
		return nil, notes, nil
	}
	return g.bytes(), notes, nil
}

// replayed makes the change once more in the saved text.
func (f configFile) replayed(saved []byte, taken takenEntries, now map[string]globalEntry) *globalConfig {
	g, _ := f.parse(saved)
	for _, e := range taken.removed {
		_ = g.drop(e)
	}
	for _, e := range taken.added {
		if there := now[e.key()]; there.is(e) {
			_ = g.put(there, nil)
		}
	}
	return g
}

// errNoGlobal reports a global config that is gone, or that MCPScope cannot edit.
var errNoGlobal = errors.New("the file cannot be changed")

// editGlobal changes the servers in a global config that is there.
func (c *change) editGlobal(path string, edit func(now []byte) ([]byte, error)) error {
	return c.editFile(path, 0, func(now []byte) ([]byte, error) {
		if now == nil {
			return nil, fmt.Errorf("%w: it is gone", errNoGlobal)
		}
		return edit(now)
	})
}

// editFile changes a config file in one write. The agent can write the file at the same time, and then
// the edit starts again from the new text. The text is nil without a file: edit can make one, and it can
// take one away. The file gets the given mode, and 0 keeps the one that it has.
func (c *change) editFile(path string, mode os.FileMode, edit func(now []byte) ([]byte, error)) error {
	return renderer.Again(func() error { return c.editFileOnce(path, mode, nil, edit) })
}

func (c *change) editFileOnce(path string, mode os.FileMode, ready func() error, edit func(now []byte) ([]byte, error)) error {
	file, now, err := describe(realPath(path)) // a write must not replace a link of the owner
	if err != nil {
		return err
	}
	switch file.EntryType {
	case "dir":
		return fmt.Errorf("%w: a folder is in its place", errNoGlobal)
	case "symlink":
		return fmt.Errorf("%w: it is a link to a file that is gone", errNoGlobal)
	}
	next, err := edit(now)
	if err != nil {
		return err
	}
	return c.replaceWith(file, now, next, mode, ready)
}

// replace writes a new text for a file, unless it has that already. file says how it is now.
func (c *change) replace(file BackedUpItem, now, next []byte, mode os.FileMode) error {
	return c.replaceWith(file, now, next, mode, nil)
}

func (c *change) replaceWith(file BackedUpItem, now, next []byte, mode os.FileMode, ready func() error) error {
	keep := mode == 0
	if keep {
		mode = os.FileMode(file.Mode)
	}
	if mode == 0 || renderer.HasToken(next) && !c.failed { // a change that goes back leaves the file as it was
		mode = 0o600 // only the owner may read it
	}
	if sameText(now, next) && (next == nil || keep || mode == os.FileMode(file.Mode)) {
		return nil
	}
	opts := c.options()
	opts.Ready = ready
	return opts.ReplaceFile(file.OriginalPath, now, next, mode)
}

// SameGlobalServers lets an import retain an unrelated save by an agent.
// A different entry or a new duplicate invalidates the reviewed plan.
func SameGlobalServers(path string, before, after []byte) bool {
	a, err := parseGlobal(path, before)
	if err != nil {
		return false
	}
	b, err := parseGlobal(path, after)
	if err != nil {
		return false
	}
	left, right := a.entries(), b.entries()
	byName := func(x, y globalEntry) int { return strings.Compare(x.key(), y.key()) }
	slices.SortStableFunc(left, byName)
	slices.SortStableFunc(right, byName)
	return slices.EqualFunc(left, right, func(x, y globalEntry) bool {
		return x.is(y.EntryRef) && a.twice(x.EntryRef) == b.twice(y.EntryRef)
	})
}

// WriteGlobalConfigVerified writes a global config whose text is still old. It verifies that the resolved
// symlink referent has not swapped since snapshotting and preserves the referent's original file mode. opts are those
// of the change that it belongs to.
func WriteGlobalConfigVerified(opts renderer.Options, path, expectedTarget string, mode os.FileMode, old, raw []byte) error {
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
	return opts.ReplaceFile(target, old, raw, mode)
}
