package renderer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// ownNote is the comment in a file that MCPScope writes into. JSON has no other place for it.
const ownNote = marker + ": MCPScope keeps its own servers here up to date and leaves the others alone"

// sharedJSON names a JSON file that MCPScope edits together with its owner. Only the entries
// that MCPScope wrote belong to it. Every other server and key stays as it is.
type sharedJSON struct {
	vendor, wt, path, key, marker string

	object    []string  // where the servers are
	first     [2]string // the member that a file made by MCPScope begins with
	note      bool      // first is a comment that also goes into a file of the owner
	removable bool      // a file that MCPScope made goes away when nothing else is left in it

	link      bool                       // the path is a link that the file replaces
	linkedDir string                     // the folder of the file is a link that a real one replaces
	target    string                     // where that link of the owner leads
	whole     bool                       // an old version wrote everything except passed
	unknown   bool                       // MCPScope wrote into the file, and no receipt tells what
	passed    map[string]json.RawMessage // see receipt.Passthrough
	extra     map[string]json.RawMessage // entries of a plugin that this file replaces
	effect    string                     // what else goes away, for the report
}

func (r *reconciler) reconcileShared(t sharedJSON, desired map[string]any) error {
	// Claude Code rewrites its settings all day. Then the edit starts again from the new text.
	return Again(func() error { return r.editShared(t, desired) })
}

func (r *reconciler) editShared(t sharedJSON, desired map[string]any) error {
	old, err := readFile(t.path)
	if fi, err := os.Lstat(t.path); err == nil && !fi.Mode().IsRegular() && !t.link {
		return r.leaveText(t, old, "it is not a regular file")
	}
	if err != nil {
		return r.unreadable(t.vendor, t.path, err)
	}
	if old == nil && len(desired) == 0 && t.linkedDir == "" {
		rec := r.files[t.key]
		if delete(r.files, t.key); r.clean {
			return r.reportLink(t.vendor, t.path, rec.Link)
		}
		return r.action(t.vendor, t.path, "unchanged", "")
	}
	doc, err := ParseJSON(old)
	if err != nil {
		return r.leaveText(t, old, "it is "+err.Error()+", so MCPScope cannot edit it without losing something")
	}
	names, entries, err := doc.Entries(t.object...)
	if err != nil {
		return r.leaveText(t, old, err.Error())
	}
	rec := r.files[t.key]
	// Somebody copied the file, or the receipts are gone.
	t.unknown = rec.SHA == "" && (traced(t.vendor, t.path, old) || r.forgot(t.vendor) && r.traces)
	plan := r.planEntries(t, rec, old, names, entries, desired, doc.Twice(t.object...))
	b3 := t.note && doc.writtenByB3(t.first[0])
	switch {
	case b3 && !r.Takeover && !r.clean:
		return r.refuse(t.vendor, t.path, "refused_foreign", "B3 manages this file", r.takeoverCommand())
	case len(plan.twice) > 0:
		return r.refuse(t.vendor, t.path, "refused_foreign", TwiceReason(plan.twice), "")
	case len(plan.changed) > 0:
		return r.refuse(t.vendor, t.path, "refused_drift", changedReason(plan.changed), r.takeoverCommand())
	case len(plan.foreign) > 0:
		return r.refuse(t.vendor, t.path, "refused_foreign", foreignReason(plan.foreign), r.takeoverCommand())
	}

	if old == nil && t.first[0] != "" {
		_, _ = doc.Set(nil, t.first[0], t.first[1])
	}
	for _, name := range plan.drop {
		doc.DropLast(t.object, name) // the user can have the same name above it, and that one stays
	}
	for _, name := range plan.set {
		made, err := doc.Set(t.object, name, desired[name])
		if err != nil {
			return err
		}
		rec.Made = max(rec.Made, made)
	}
	for _, name := range sortedKeys(t.extra) {
		if _, there := entries[name]; there || r.served(t.vendor)[name] {
			continue
		}
		if _, err := doc.Set(t.object, name, t.extra[name]); err != nil {
			return err
		}
		plan.others[name] = t.extra[name]
	}
	made := t.removable && old != nil && rec.Preimage == "" && (t.whole || rec.SHA != "" || t.unknown)
	if r.clean && t.note && marked(t.vendor, t.path, doc.Bytes()) {
		doc.Drop(nil, t.first[0])
	} else if _, there := doc.member(doc.root().at, t.first[0]); t.note && (b3 && r.Takeover || !there && len(plan.set) > 0) {
		_, _ = doc.Set(nil, t.first[0], t.first[1], t.first[0])
	}
	if len(desired) == 0 {
		doc.DropEmpty(t.object, rec.Made)
		rec.Made = 0
	}
	next := doc.Bytes()
	switch {
	case !r.clean || !doc.blank(t):
	case made:
		next = nil
	case rec.Preimage == digest(nil):
		next = []byte{} // it was empty
	}
	return r.applyShared(t, old, next, rec, plan, desired)
}

func (r *reconciler) applyShared(t sharedJSON, old, next []byte, rec receipt, plan entryPlan, desired map[string]any) error {
	rec.Marker = t.marker
	if !t.removable { // Claude Code's own settings, with the entries of many folders
		rec.Folder = t.wt
	}
	rec.Servers = map[string]string{}
	for name, value := range desired {
		if !slices.Contains(plan.equal, name) {
			rec.Servers[name] = entryHash(value)
		}
	}
	rec.ByEntry = t.note
	if t.removable {
		rec.Passthrough = plan.others
	}
	if len(desired) > 0 && t.removable {
		if err := r.hide(t.wt, t.vendor); err != nil {
			return err
		}
	}
	if t.linkedDir != "" {
		if ok, err := r.unlink(t.vendor, t.wt, t.linkedDir); !ok {
			return err
		}
		old = nil
	}
	if t.target != "" {
		rec.Link = t.target
	}
	if err := r.apply(t.vendor, t.key, t.path, old, next, rec, t.link, sentence(keptNote(plan.kept), r.lostNote(plan.drop), t.effect)); err != nil {
		return err
	}
	if len(desired) == 0 && !t.removable {
		delete(r.files, t.key) // nothing of MCPScope is left in the settings
	}
	if len(plan.unsure) > 0 {
		_ = r.action(t.vendor, t.path, "kept", "kept "+entryList(plan.unsure)+", because nothing tells whether MCPScope wrote "+itOrThem(plan.unsure))
	}
	if len(plan.both) > 0 {
		_ = r.action(t.vendor, t.path, "kept", "kept "+entryList(plan.both)+", because "+TwiceReason(plan.both))
	}
	return r.reportLink(t.vendor, t.path, rec.Link)
}

// leaveText refuses a file that MCPScope cannot edit. While cleaning it does so only when
// entries of MCPScope stay there.
func (r *reconciler) leaveText(t sharedJSON, text []byte, reason string) error {
	if r.clean {
		if !ownText.Match(text) {
			return nil
		}
		reason += ", so the entries of MCPScope stay in it"
	}
	status := "refused_foreign"
	if r.files[t.key].SHA != "" { // it was a file that MCPScope could edit
		status = "refused_drift"
	}
	return r.refuse(t.vendor, t.path, status, reason, r.withoutCommand(t.vendor))
}

// entryPlan says what happens to the entries of a shared file.
type entryPlan struct {
	set, drop []string
	changed   []string                   // MCPScope's own, but somebody changed them: it must not write them
	foreign   []string                   // somebody else's under a name that MCPScope needs
	twice     []string                   // the same, and the name is there twice
	both      []string                   // no more needed, but the name is there twice, and MCPScope did not write the last one
	kept      []string                   // once MCPScope's own, now somebody else's
	equal     []string                   // somebody else's, and just what MCPScope would write
	unsure    []string                   // the same while cleaning, when nothing tells whose they are
	others    map[string]json.RawMessage // everything that is not MCPScope's
}

func (r *reconciler) planEntries(t sharedJSON, rec receipt, old []byte, names []string, entries map[string]json.RawMessage, desired map[string]any, twice []string) entryPlan {
	plan := entryPlan{others: map[string]json.RawMessage{}}
	served := r.served(t.vendor)
	for _, name := range names {
		value := decodeEntry(entries[name])
		want, wanted := desired[name]
		author := r.author(t, rec, old, name, value)
		mine := author == ours
		switch {
		case wanted && entryHash(value) == entryHash(want):
			if mine = author != theirs || r.Takeover; !mine {
				plan.equal = append(plan.equal, name)
			}
		case author != ours && slices.Contains(twice, name) && (wanted || r.Takeover && served[name]):
			plan.twice = append(plan.twice, name)
		case author == ours, r.Takeover && served[name], r.clean && leadsHere(value):
			if mine = true; wanted {
				plan.set = append(plan.set, name)
			} else {
				plan.drop = append(plan.drop, name)
			}
		case author == theirs:
			if wanted {
				plan.foreign = append(plan.foreign, name)
			} else if rec.SHA == "" && r.forgot(t.vendor) && r.writes(t, name, value) {
				plan.unsure = append(plan.unsure, name)
			}
		case r.Takeover && pointsHere(r.m, name, value):
			mine = true
			plan.drop = append(plan.drop, name)
		case wanted || pointsHere(r.m, name, value):
			plan.changed = append(plan.changed, name)
		case slices.Contains(twice, name):
			plan.both = append(plan.both, name)
		default:
			plan.kept = append(plan.kept, name)
		}
		if !mine {
			plan.others[name] = entries[name]
		}
	}
	for _, name := range sortedKeys(desired) {
		if _, there := entries[name]; !there {
			plan.set = append(plan.set, name)
		}
	}
	return plan
}

// writtenByB3 reports whether the comment of a file says that B3 generates it. B3 would then
// write over the entries of MCPScope.
func (d *JSONDoc) writtenByB3(comment string) bool {
	at, there := d.member(d.root().at, comment)
	return there && scanner.DetectForeignManager("", "", string(d.src[at.value:at.end])) == "b3"
}

type author int

const (
	theirs  author = iota
	ours           // MCPScope wrote it
	changed        // MCPScope wrote it, and somebody changed it since
)

// author tells who wrote an entry of a shared file.
func (r *reconciler) author(t sharedJSON, rec receipt, old []byte, name string, value any) author {
	if hash, ok := rec.Servers[name]; ok {
		if hash == entryHash(value) || hash == digest(encode(value)) || r.forAnother(name, value) {
			return ours
		}
		return changed
	}
	passed := rec.Passthrough
	if t.whole {
		passed = t.passed
	}
	if _, foreign := passed[name]; foreign {
		return theirs
	}
	whole := rec.whole(t.key)
	if t.whole || whole && rec.SHA == digest(old) {
		return ours
	}
	own := r.ownPart(t, rec, name, value) // somebody changed the file since, so compare
	switch {
	case !pointsHere(r.m, name, value) && !((whole || t.unknown) && r.writes(t, name, own)):
		return theirs
	case entryHash(own) != entryHash(value):
		return changed
	}
	return ours
}

// writes reports whether an entry is just as MCPScope writes it for a server that it knows.
func (r *reconciler) writes(t sharedJSON, name string, value any) bool {
	srv, known := r.m.Servers[name]
	want := r.entry(t.wt, t.vendor, name, srv)
	if entry, _ := value.(map[string]any); t.vendor == "agy" && want["command"] != nil {
		if want["cwd"] = entry["cwd"]; entry["cwd"] == nil { // version 0.3 wrote no folder, and all variables
			delete(want, "cwd")
			if _, _, env := r.stdio(name, srv); len(env) > 0 {
				want["env"] = env
			}
		}
	}
	return known && entryHash(value) == entryHash(want)
}

// ownNames are the names that MCPScope writes into an entry, and into the headers in it. What Codex saves about
// tools stays with every change, so it counts here too.
var ownNames = map[string][]string{
	"claude":   {"type", "url", "headers", "command", "args", "env"},
	"codex":    {"enabled", "url", "http_headers", "command", "args", "env", "env_vars", "startup_timeout_sec", "tools"},
	"agy":      {"url", "headers", "command", "args", "env", "cwd"},
	"opencode": {"type", "url", "headers", "oauth", "command", "environment"},
	"headers":  {"Authorization", "X-MCPScope-Worktree"},
}

// ownPart returns an entry without what somebody added to it, such as a timeout.
func (r *reconciler) ownPart(t sharedJSON, rec receipt, name string, value any) any {
	own := only(value, ownNames[t.vendor])
	own["headers"], own["http_headers"] = only(own["headers"], ownNames["headers"]), only(own["http_headers"], ownNames["headers"])
	if srv, known := r.m.Servers[name]; known {
		variables := sortedKeys(srv.Env)
		own["env"], own["environment"] = only(own["env"], variables), only(own["environment"], variables)
	}
	if rec.whole(t.key) && own["cwd"] != any(t.wt) { // version 0.3 wrote no folder
		delete(own, "cwd")
	}
	maps.DeleteFunc(own, func(_ string, value any) bool { group, ok := value.(map[string]any); return ok && len(group) == 0 })
	return own
}

// only returns a group of settings without other names than these.
func only(value any, names []string) map[string]any {
	all, _ := value.(map[string]any)
	group := map[string]any{}
	for _, name := range names {
		if all[name] != nil {
			group[name] = all[name]
		}
	}
	return group
}

func decodeEntry(raw []byte) (value any) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&value)
	return value
}

func entryHash(value any) string { return digest(encodeNoEscape(value)) }

// pointsHere reports whether an entry sends its agent to MCPScope for a server. Nobody else writes such an
// entry, so under the name of the server it is MCPScope's own even when no receipt tells.
func pointsHere(m *manifest.Manifest, server string, value any) bool {
	_, id, here := leadsTo(value)
	return here && (id == server || id == m.Servers[server].EffectiveBrokerID(server))
}

// leadsHere reports whether an entry sends its agent to MCPScope at all. Its owner can have given it any
// name, and the access token is in it.
func leadsHere(value any) bool {
	_, _, here := leadsTo(value)
	return here
}

// forAnother reports whether an entry sends its agent to MCPScope for another repository. MCPScope
// wrote that one too, when the folder had its own entry in the manifest or another name.
func (r *reconciler) forAnother(name string, value any) bool {
	slug, _, _ := leadsTo(value)
	return pointsHere(r.m, name, value) && slug != "" && slug != r.slug
}

// leadsTo returns the repository and the server that an entry names when it sends its agent to MCPScope. Very
// old entries name no repository.
func leadsTo(value any) (slug, server string, here bool) {
	found := scanner.ExtractJSONServerMap(map[string]any{"": value})
	if len(found) != 1 {
		return "", "", false
	}
	if found[0].Transport != "http" {
		return scanner.ParseStdioShimArgs(found[0].Command, found[0].Args)
	}
	u, err := url.Parse(found[0].URL)
	if err != nil || !found[0].AlreadyBrokered {
		return "", "", false
	}
	if slug, gateway := manifest.ParseGatewayPath(u.Path); gateway {
		return slug, manifest.GatewayServerName, true
	}
	return manifest.ParseBrokerPath(u.Path)
}

// served returns the names that MCPScope answers for in the config of an agent, also when a
// server is off or comes through the gateway. Only these may be taken over: any other server
// would be gone for the agent.
func (r *reconciler) served(v string) map[string]bool {
	out := map[string]bool{}
	for _, name := range r.gatewayName() {
		out[name] = true
	}
	for name := range r.repo.Servers {
		srv, ok := r.m.Servers[name]
		if ok && srv.AllowsVendor(v) && (srv.Transport != "http" || srv.UsesDaemonProxy()) {
			out[name] = true
		}
	}
	return out
}

// blank reports whether nothing is left but what MCPScope itself puts into a new file.
func (d *JSONDoc) blank(t sharedJSON) bool {
	for depth := range len(t.object) + 1 {
		names, values, err := d.Entries(t.object[:depth]...)
		if err != nil {
			return false
		}
		for _, name := range names {
			starts := depth == 0 && name == t.first[0] && decodeEntry(values[name]) == any(t.first[1])
			if !starts && (depth == len(t.object) || name != t.object[depth]) {
				return false
			}
		}
	}
	return true
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// servers returns the entries that MCPScope wants in the config of an agent.
func (r *reconciler) servers(wt, v string) map[string]any {
	names, configs := enabledServersForVendor(r.m, r.repo, v)
	result := map[string]any{}
	if r.repo.GatewayEnabled() {
		entry := r.httpEntry(v, r.m.BrokerGatewayEndpointURL(r.slug), wt)
		if v == "opencode" {
			entry = openCodeEntry(entry)
		}
		result[manifest.GatewayServerName] = entry
	}
	for _, name := range names {
		result[name] = r.entry(wt, v, name, configs[name])
	}
	return result
}

// entry returns the entry of one server for an agent that reads JSON.
func (r *reconciler) entry(wt, v, name string, srv manifest.ServerConfig) map[string]any {
	entry := map[string]any{}
	if srv.UsesDaemonStdio() {
		entry = r.httpEntry(v, r.m.BrokerRepoEndpointURL(r.slug, name, srv), wt)
	} else if srv.Transport == "http" {
		entry = r.httpEntry(v, r.m.BrokerRepoEndpointURL(r.slug, name, srv), "")
	} else {
		cmd, args, env := r.stdio(name, srv)
		env = environment(v, srv, env)
		entry["command"] = cmd
		entry["args"] = args
		if len(env) > 0 {
			entry["env"] = env
		}
		if v == "agy" { // else Antigravity starts the command in the folder of the plugin
			entry["cwd"] = wt
		}
	}
	if v == "opencode" {
		return openCodeEntry(entry)
	}
	return entry
}

// httpEntry leads an agent to the service. With wt, a command starts in that folder.
func (r *reconciler) httpEntry(v, endpoint, wt string) map[string]any {
	headers := map[string]string{"Authorization": "Bearer " + r.token}
	if wt != "" {
		headers["X-MCPScope-Worktree"] = wt
	}
	entry := map[string]any{"url": endpoint, "headers": headers}
	if v == "claude" {
		entry["type"] = "http"
	}
	return entry
}

// openCodeEntry converts a rendered entry to the OpenCode 2 schema. OAuth is off
// because the daemon signs in to the upstream server.
func openCodeEntry(entry map[string]any) map[string]any {
	if url, ok := entry["url"]; ok {
		return map[string]any{"type": "remote", "url": url, "headers": entry["headers"], "oauth": false}
	}
	command := []string{entry["command"].(string)}
	if args, ok := entry["args"].([]string); ok {
		command = append(command, args...)
	}
	out := map[string]any{"type": "local", "command": command}
	if env, ok := entry["env"]; ok {
		out["environment"] = env
	}
	return out
}

// passthrough returns the file with the entries that an old version kept beside its generated file,
// because they were not its own. link leads to the generated file.
func passthrough(link string) string {
	target, err := filepath.EvalSymlinks(link)
	if err != nil { // a link to nothing
		target = link
	}
	return filepath.Join(filepath.Dir(target), "claude.passthrough.json")
}

// takeOver reads the MCP entries of a file that goes away, so that they move into the one of MCPScope.
// It is not ok when nobody can read them, because they would be lost.
func (r *reconciler) takeOver(v, path string, object ...string) (servers map[string]json.RawMessage, ok bool, err error) {
	raw, err := readFile(path)
	if err != nil {
		return nil, false, r.unreadable(v, path, err)
	}
	doc, err := ParseJSON(raw)
	if err != nil {
		err = fmt.Errorf("it is %w", err)
	} else if twice := doc.Twice(object...); len(twice) > 0 {
		err = errors.New(TwiceReason(twice))
	} else {
		_, servers, err = doc.Entries(object...)
	}
	if err != nil {
		return nil, false, r.refuse(v, path, "refused_foreign", err.Error()+", so MCPScope cannot take over the servers in it", r.withoutCommand(v))
	}
	return servers, true, nil
}
