package renderer

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// ownNote is the comment in a file that MCPScope writes into. JSON has no other place for it.
const ownNote = marker + ": MCPScope keeps its own servers here up to date and leaves the others alone"

// ownNotes are this one and those of the versions 0.3 and 0.2.
var ownNotes = []string{ownNote, marker + ": managed by MCPScope", marker + ": do not hand-edit; edit manifest.json and run `mcpscope render`."}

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
	moves     bool                       // the entries have another place now, and there is no backup of what somebody changed in them
	passed    map[string]json.RawMessage // see receipt.Passthrough
	extra     map[string]json.RawMessage // entries of a plugin that this file replaces
	effect    string                     // what else goes away, for the report
}

func (r *reconciler) reconcileShared(t sharedJSON, desired map[string]any) error {
	return r.editShared(t, desired)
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
	if t.vendor == "opencode" {
		for name, text := range oldForm(doc) {
			plan.others[name] = text
			id := strings.TrimPrefix(name, direct)
			if _, there := entries[id]; !there && desired[id] != nil && !r.Takeover { // else OpenCode does not use this one
				plan.foreign = append(plan.foreign, id)
			}
		}
		slices.Sort(plan.foreign)
	}
	b3 := t.note && doc.writtenByB3(t.first[0])
	switch {
	case b3 && !r.Takeover && !r.clean:
		return r.refuse(t.vendor, t.path, "refused_foreign", "B3 manages this file", r.takeoverCommand())
	case len(plan.twice) > 0:
		return r.refuse(t.vendor, t.path, "refused_foreign", TwiceReason(plan.twice), "")
	case len(plan.changed) > 0:
		return r.refuseEntries(t.vendor, t.wt, t.path, "refused_drift", plan.changed, decodeEntry(entries[manifest.GatewayServerName]))
	case len(plan.foreign) > 0:
		return r.refuseEntries(t.vendor, t.wt, t.path, "refused_foreign", plan.foreign, decodeEntry(entries[manifest.GatewayServerName]))
	}

	if old == nil && t.first[0] != "" {
		_, _ = doc.Set(nil, t.first[0], t.first[1])
	}
	for _, name := range plan.drop {
		doc.Drop(t.object, name)
	}
	for _, name := range plan.set {
		// Reinsert a returning project entry in its former position, even
		// when other entries were added while this one was Global.
		made, err := doc.Set(t.object, name, desired[name], r.RestoreOrder[t.key]...)
		if err != nil {
			return err
		}
		rec.Made = max(rec.Made, made)
	}
	for _, name := range sortedKeys(t.extra) {
		if _, there := entries[name]; there {
			continue
		} else if r.served(t.vendor)[name] {
			plan.taken = append(plan.taken, name)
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

// settings reports whether this file is Claude Code's own settings, which hold entries for many folders.
func (t sharedJSON) settings() bool { return t.marker == "projects.mcpServers" }

func (r *reconciler) applyShared(t sharedJSON, old, next []byte, rec receipt, plan entryPlan, desired map[string]any) error {
	rec.Marker = t.marker
	if t.settings() {
		rec.Folder = t.wt
	}
	was := rec.Servers
	rec.Servers = map[string]string{}
	r.stay(t.vendor, t.path, plan.stays, &rec, was)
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
	if err := r.apply(t.vendor, t.key, t.path, old, next, rec, t.link, sentence(keptNote(plan.kept), r.lostNote(plan.drop), t.effect, r.offNote(plan.taken))); err != nil {
		return err
	}
	if len(desired)+len(plan.stays) == 0 && !t.removable {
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
// entries of MCPScope stay there, unless the file still has the access token.
func (r *reconciler) leaveText(t sharedJSON, text []byte, reason string) error {
	if r.clean {
		if !ownText.Match(text) {
			var dir string
			if t.settings() {
				dir = t.wt
			}
			return r.tokenLeft(t.vendor, t.path, text, dir)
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
	stays     []string                   // MCPScope's own, but somebody changed them, and no more needed: see starts
	taken     []string                   // the owner's, and a takeover takes them out
	equal     []string                   // somebody else's, and just what MCPScope would write
	unsure    []string                   // the same while cleaning, when nothing tells whose they are
	others    map[string]json.RawMessage // everything that is not MCPScope's
}

func (r *reconciler) planEntries(t sharedJSON, rec receipt, old []byte, names []string, entries map[string]json.RawMessage, desired map[string]any, twice []string) entryPlan {
	plan := entryPlan{others: map[string]json.RawMessage{}}
	served := r.served(t.vendor)
	for _, name := range names {
		now := jsonEntry(entries[name])
		value := now.value
		want, wanted := desired[name]
		author := r.author(t, rec, old, name, now)
		mine := author == ours
		switch {
		case wanted && entryHash(value) == entryHash(want):
			if mine = author != theirs || r.Takeover; !mine {
				plan.equal = append(plan.equal, name)
			}
		case t.moves && author != ours && leadsHere(value):
			plan.changed = append(plan.changed, name)
		case author != ours && slices.Contains(twice, name) && (wanted || r.Takeover && served[name]):
			plan.twice = append(plan.twice, name)
		case author == ours, r.Takeover && served[name], r.clean && leadsHere(value):
			if mine = true; wanted {
				plan.set = append(plan.set, name)
			} else {
				plan.drop = append(plan.drop, name)
			}
			if author != ours && !leadsHere(value) {
				plan.taken = append(plan.taken, name)
			}
		case author == theirs:
			if wanted {
				plan.foreign = append(plan.foreign, name)
			} else if rec.SHA == "" && r.forgot(t.vendor) && r.asWritten(t.vendor, t.wt, name, value) {
				plan.unsure = append(plan.unsure, name)
			}
		case r.Takeover && pointsHere(r.m, name, value):
			mine = true
			plan.drop = append(plan.drop, name)
		case wanted || pointsHere(r.m, name, value):
			plan.changed = append(plan.changed, name)
		case slices.Contains(twice, name):
			plan.both = append(plan.both, name)
		case r.starts(t.vendor, t.wt, name, value):
			plan.stays = append(plan.stays, name)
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

// author says whose an entry is. MCPScope knows what it wrote, and it never guesses that from a look at the disk
// afterwards. So an entry is its own in two cases: a receipt has the hash of just this entry, or it is to the last value
// what MCPScope writes for the server, the repository and the folder that the entry names. Everything else in it is a
// change that somebody made. Then the entry stays, and the report names it. This counts for the files of all agents.
type author int

const (
	theirs  author = iota
	ours           // MCPScope wrote it
	changed        // MCPScope wrote it, and somebody changed it since
)

// author tells who wrote an entry. old is the text of the file.
func (r *reconciler) author(t sharedJSON, rec receipt, old []byte, name string, now fileEntry) author {
	asWritten := func() bool { return !now.noted && r.asWritten(t.vendor, t.wt, name, now.value) }
	if hash, known := rec.Servers[name]; known {
		if slices.Contains(now.hashes, hash) {
			return ours
		}
		if !asWritten() {
			return changed
		}
		r.second = r.second || r.fromAnother(now.value)
		return ours
	}
	passed := rec.Passthrough
	if t.whole {
		passed = t.passed
	}
	if _, foreign := passed[name]; foreign {
		return theirs
	}
	whole := rec.whole(t.key)
	if t.whole || whole && rec.isOf(old) {
		return ours
	}
	here, wrote := pointsHere(r.m, name, now.value), whole || t.unknown // MCPScope wrote into the file
	switch {
	case !here && !wrote:
		return theirs
	case asWritten():
		return ours
	case here || r.served(t.vendor)[name]:
		return changed
	}
	return theirs
}

// fromAnother reports whether an entry has the access token of another MCPScope.
func (r *reconciler) fromAnother(value any) bool {
	entry, _ := value.(map[string]any)
	headers, _ := entry["headers"].(map[string]any)
	token, _ := headers["Authorization"].(string)
	return !r.clean && token != "" && token != "Bearer "+r.token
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
	at := d.root().at
	for depth := 0; ; depth++ {
		inner := 0
		for _, m := range d.members(at) {
			switch value := d.src[m.value:m.end]; {
			case depth == 0 && m.key == t.first[0] && decodeEntry(value) == any(t.first[1]):
			case inner == 0 && depth < len(t.object) && m.key == t.object[depth] && value[0] == '{': // a second one is not MCPScope's
				inner = m.value
			default:
				return false
			}
		}
		if inner == 0 {
			return true
		}
		at = inner
	}
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// servers returns the entries that MCPScope wants in the config of an agent.
func (r *reconciler) servers(wt, v string) map[string]any {
	names, configs := enabledServersForVendor(r.m, r.repo, v)
	result := map[string]any{}
	for _, name := range append(names, r.gatewayName()...) {
		result[name] = r.entry(wt, v, name, configs[name])
	}
	return result
}

// entry returns the entry of one server. For Codex it is the table in the form of the others.
func (r *reconciler) entry(wt, v, name string, srv manifest.ServerConfig) map[string]any {
	entry := map[string]any{}
	if v == "codex" {
		text := tomlDoc{owned: map[string]bool{}}.render(r, wt, []string{name}, map[string]manifest.ServerConfig{name: srv})
		doc, _ := parseCodex(text)
		return doc.table(name)
	} else if name == manifest.GatewayServerName {
		entry = r.httpEntry(v, r.m.BrokerGatewayEndpointURL(r.slug), wt)
	} else if r.slug == manifest.GlobalScope && srv.UsesDaemonProxy() {
		entry = r.httpEntry(v, r.m.GlobalEndpoint(name), "")
	} else if srv.UsesDaemonStdio() {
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
		if v == "agy" && r.slug != manifest.GlobalScope { // else Antigravity starts the command in the folder of the plugin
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
		headers["X-MCPScope-Worktree"] = manifest.InHeader(wt)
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
		err = fmt.Errorf("it has %s twice", entryList(twice))
	} else {
		_, servers, err = doc.Entries(object...)
	}
	if err != nil {
		return nil, false, r.refuse(v, path, "refused_foreign", err.Error()+", so MCPScope cannot take over the servers in it", r.withoutCommand(v))
	}
	return servers, true, nil
}
