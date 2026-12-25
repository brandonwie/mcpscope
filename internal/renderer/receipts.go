package renderer

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

type receipt struct {
	Path        string            `json:"path"`
	Vendor      string            `json:"vendor"`
	SHA         string            `json:"sha256"`
	Marker      string            `json:"managed_marker"`
	Preimage    string            `json:"preimage_sha256,omitempty"`
	Passthrough map[string]any    `json:"passthrough,omitempty"`
	Servers     map[string]string `json:"server_hashes,omitempty"`
}

type reconciler struct {
	Options
	m                 *manifest.Manifest
	slug, root, token string
	repo              manifest.RepoConfig
	report            *Report
	files             map[string]receipt
	unlinked          bool // an old link is gone, and the files in its place have to come
}

const pluginDir = ".agents/plugins/" + agyPluginName
const marker = "mcpscope-generated"

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }
func encode(v any) []byte       { b, _ := json.MarshalIndent(v, "", "  "); return append(b, '\n') }
func encodeNoEscape(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return buf.Bytes()
}

func (r *reconciler) run() (retErr error) {
	path := filepath.Join(manifest.ReceiptsDir(r.StateDir), r.slug+".json")
	r.files = map[string]receipt{}
	old, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(old, &r.files); err != nil || r.files == nil {
			return fmt.Errorf("invalid receipt %s", path)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	flushReceipt := func() error {
		if r.CheckOnly || r.DryRun || errors.Is(r.stopped(), ErrGivenUp) {
			return nil
		}
		if len(r.files) == 0 {
			if old != nil {
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					return err
				}
				old = nil
			}
			return nil
		}
		data := encode(r.files)
		if bytes.Equal(old, data) {
			return nil
		}
		if err := atomicWriteFile(path, data, 0600); err != nil {
			return err
		}
		old = data
		return nil
	}
	defer func() {
		if retErr != nil {
			if ferr := flushReceipt(); ferr != nil {
				retErr = errors.Join(retErr, ferr)
			}
		}
	}()
	roots := []string{r.root}
	if r.repo.Worktrees != "none" || r.clean {
		roots = append(roots, LinkedWorktrees(r.root)...)
	}
	vendors := r.repo.Vendors
	if r.clean {
		vendors = []string{"claude", "codex", "agy", "opencode"}
	}
	var legacy map[string]string
	if r.clean {
		legacy, err = LegacyFiles(r.root)
		if err != nil {
			return err
		}
	}
	for _, wt := range roots {
		write := func() ([]Action, error) { return r.attachAll(wt, vendors, flushReceipt) }
		if r.EachFolder == nil {
			_, err = write()
		} else {
			err = r.EachFolder(wt, write)
		}
		if errors.Is(err, fs.SkipAll) {
			break
		}
		if err != nil {
			return err
		}
	}
	if r.CheckOnly || r.DryRun {
		return nil
	}
	if r.clean && !r.report.Refused {
		if _, err := RemoveLegacy(r.root, legacy); err != nil {
			return err
		}
	}
	return flushReceipt()
}

func (r *reconciler) action(v, path, status, detail string) error {
	if strings.HasPrefix(status, "refused") {
		r.report.Refused = true
	}
	if status == "drift" || status == "refused_drift" {
		r.report.Drifted = true
	}
	r.report.Actions = append(r.report.Actions, Action{r.slug, v, path, status, detail})
	return nil
}

func ClaudeConfigPath(dir string) string {
	if dir == "" {
		dir = os.Getenv("CLAUDE_CONFIG_DIR")
	}
	if dir == "" {
		dir, _ = os.UserHomeDir()
	}
	return filepath.Join(dir, ".claude.json")
}

// Accept only the exact targets created by the legacy renderer.
func (r *reconciler) legacyTarget(link, target, part string) bool {
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(link), target)
	}
	home, _ := os.UserHomeDir()
	for _, base := range []string{filepath.Join(r.root, ".local", "mcpscope"), filepath.Join(home, ".local", "state", "mcpscope", "rendered", r.slug), filepath.Join(r.StateDir, "rendered", r.slug)} {
		expected := filepath.Join(base, part)
		if filepath.Clean(target) == expected {
			return true
		}
		a, ea := filepath.EvalSymlinks(target)
		b, eb := filepath.EvalSymlinks(expected)
		if ea == nil && eb == nil && a == b {
			return true
		}
	}
	return false
}

// attachAll does the work in one folder, and returns what it did there. It saves the receipts
// after each change: somebody can kill the program, or a drive can stop to answer, and then a
// file that they do not name looks like the file of another tool.
func (r *reconciler) attachAll(wt string, vendors []string, save func() error) ([]Action, error) {
	before := len(r.report.Actions)
	for _, v := range vendors {
		r.unlinked = false
		err := r.stopped()
		if err == nil {
			done := len(r.report.Actions)
			err = r.attach(wt, v)
			if slices.ContainsFunc(r.report.Actions[done:], Action.changed) {
				_ = save() // When this does not work, the last one tells it.
			}
		}
		if err != nil {
			return r.report.Actions[before:], err
		}
	}
	return r.report.Actions[before:], nil
}

// stopped asks the caller, except when an old link is gone already: the new file has the
// servers of the user that were behind it.
func (r *reconciler) stopped() error {
	if r.Stopped == nil || r.unlinked {
		return nil
	}
	return r.Stopped()
}

func (r *reconciler) attach(wt, v string) error {
	if v == "opencode" {
		return r.attachOpenCode(wt)
	}
	rel, part := ".mcp.json", "claude.mcp.json"
	var carried map[string]any // servers of a B3 AGY plugin that takeover replaces
	switch v {
	case "codex":
		rel, part = ".codex", "codex"
	case "agy":
		rel, part = pluginDir, "agy/"+agyPluginName
		for _, parent := range []string{".agents", ".agents/plugins"} {
			p := filepath.Join(wt, parent)
			if fi, err := os.Lstat(p); err == nil && !fi.IsDir() {
				return r.action(v, p, "refused_foreign", "not a physical directory")
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		b3Plugin := filepath.Join(wt, ".agents/plugins/b3-repo-mcp")
		if _, err := os.Lstat(b3Plugin); err == nil && !r.clean {
			if !r.Takeover {
				return r.action(v, filepath.Join(wt, rel), "refused_foreign", "B3 plugin already present")
			}
			if carried, err = pluginServers(b3Plugin); err != nil {
				return err
			}
			if !r.DryRun && !r.CheckOnly {
				if err := os.RemoveAll(b3Plugin); err != nil {
					return err
				}
			}
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	stub := filepath.Join(wt, rel)
	fi, err := os.Lstat(stub)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	link := fi != nil && fi.Mode()&os.ModeSymlink != 0
	if link {
		target, e := os.Readlink(stub)
		if e != nil {
			return e
		}
		if !r.legacyTarget(stub, target, part) && !r.Takeover {
			return r.action(v, stub, "refused_foreign", "unexpected symlink")
		}
	}
	check := rel
	if v == "codex" && !link {
		check += "/config.toml"
	}
	tracked, err := gitTracked(wt, check)
	if err != nil {
		return r.action(v, stub, "refused_tracked", err.Error())
	}
	if v == "claude" && r.clean && r.files[ClaudeConfigPath(r.ClaudeConfigDir)+"#"+wt].SHA != "" {
		if err := r.fallback(wt); err != nil {
			return err
		}
	}
	if tracked {
		if v == "claude" && r.repo.ClaudeLocalFallback && !r.clean {
			return r.fallback(wt)
		}
		if r.clean {
			return nil
		}
		return r.action(v, stub, "refused_tracked", "git-tracked attachment")
	}
	if r.clean && link {
		if err := os.Remove(stub); err != nil {
			return err
		}
		return r.action(v, stub, "removed", "legacy link")
	}
	if r.EnsureExclude && !r.DryRun && !r.CheckOnly && !r.clean {
		pattern := rel
		if v == "codex" {
			pattern += "/config.toml"
		}
		if err := r.ensureGitInfoExclude(wt, []string{"/" + pattern}); err != nil {
			return err
		}
	}
	paths := []string{stub}
	switch v {
	case "codex":
		paths = []string{filepath.Join(stub, "config.toml")}
	case "agy":
		paths = []string{filepath.Join(stub, "plugin.json"), filepath.Join(stub, "mcp_config.json")}
	}
	removedOwned := false
	for _, p := range paths {
		if !link || v != "claude" {
			if info, e := os.Lstat(p); e == nil && !info.Mode().IsRegular() {
				return r.action(v, p, "refused_foreign", "expected regular file")
			} else if e != nil && !os.IsNotExist(e) {
				return e
			}
		}
		old, e := os.ReadFile(p)
		if e != nil && !os.IsNotExist(e) {
			return e
		}
		if old == nil && r.clean {
			delete(r.files, p)
			continue
		}
		rec := r.files[p]
		if v != "codex" && rec.SHA != "" && old != nil && rec.SHA != digest(old) && !r.Takeover {
			return r.action(v, p, "refused_drift", "file modified since last MCPScope render (receipt SHA mismatch)")
		}
		if !link && old != nil && rec.SHA == "" && !marked(v, p, old) && !r.Takeover && v != "codex" {
			return r.action(v, p, "refused_foreign", "unmanaged file")
		}
		var next []byte
		if v == "codex" {
			text := string(old)
			if scanner.DetectForeignManager(p, "", text) == "b3" && !r.Takeover {
				return r.action(v, p, "refused_foreign", "B3 managed")
			}
			d, e := parseCodex(text)
			if e != nil {
				return r.action(v, p, "refused_drift", e.Error())
			}
			if len(rec.Servers) > 0 && old != nil && !r.Takeover {
				wantIDs := map[string]bool{}
				for id := range rec.Servers {
					wantIDs[id] = true
				}
				curHashes := d.serverHashes(wantIDs)
				for id, wantHash := range rec.Servers {
					if curHash, ok := curHashes[id]; ok && curHash != wantHash {
						return r.action(v, p, "refused_drift", "modified MCPScope-managed Codex table "+id)
					}
				}
			} else if rec.SHA != "" && old != nil && rec.SHA != digest(old) && !d.marked && !r.Takeover {
				return r.action(v, p, "refused_drift", "receipt mismatch and missing Codex ownership marker")
			}
			if r.clean {
				if !d.marked {
					continue
				}
				remaining := d.without(d.owned)
				if strings.TrimSpace(remaining) != "" {
					next = []byte(remaining)
				}
			} else {
				names, servers := enabledServersForVendor(r.m, r.repo, v)
				if r.Takeover {
					d.removeB3Markers()
				}
				result, e := d.render(r, wt, names, servers)
				if e != nil {
					return r.action(v, p, "refused_foreign", e.Error())
				}
				next = []byte(result)
				if nd, pe := parseCodex(result); pe == nil {
					rec.Servers = nd.serverHashes(nd.owned)
				}
			}
		} else if !r.clean {
			if filepath.Base(p) == "plugin.json" {
				next = encode(map[string]string{"name": agyPluginName, "version": "0.3.0-dev", "description": "MCPScope managed per-repo MCP plugin"})
			} else {
				if r.Takeover && len(old) > 0 && !marked(v, p, old) {
					var doc struct {
						Servers map[string]any `json:"mcpServers"`
					}
					if err := json.Unmarshal(old, &doc); err != nil {
						return err
					}
					rec.Passthrough = doc.Servers
					for id := range r.repo.Servers {
						delete(rec.Passthrough, id)
					}
				}
				if v == "claude" && link {
					target, err := filepath.EvalSymlinks(stub)
					if err == nil {
						data, e := os.ReadFile(filepath.Join(filepath.Dir(target), "claude.passthrough.json"))
						if e == nil {
							if err := json.Unmarshal(data, &rec.Passthrough); err != nil {
								return err
							}
						} else if !os.IsNotExist(e) {
							return e
						}
					}
				}
				for id, srv := range carried {
					if _, managed := r.repo.Servers[id]; managed {
						continue
					}
					if rec.Passthrough == nil {
						rec.Passthrough = map[string]any{}
					}
					if _, kept := rec.Passthrough[id]; !kept {
						rec.Passthrough[id] = srv
					}
				}
				servers := r.servers(wt, v)
				for k, val := range rec.Passthrough {
					if _, ok := servers[k]; !ok && r.repo.Servers[k].EffectiveExposure() != "gateway" && (!r.repo.GatewayEnabled() || k != manifest.GatewayServerName) {
						servers[k] = val
					}
				}
				next = encode(map[string]any{"_comment": marker + ": managed by MCPScope", "mcpServers": servers})
			}
		}
		if link && !r.CheckOnly && !r.DryRun {
			if err := r.stopped(); err != nil {
				return err
			}
			if err := os.Remove(stub); err != nil {
				return err
			}
			r.unlinked = true
			link = false
			old = nil
		}
		if r.clean && next == nil {
			removedOwned = true
		}
		if err := r.apply(v, p, p, old, next, rec, link); err != nil {
			return err
		}
	}
	if removedOwned && v != "claude" && fi != nil && fi.IsDir() {
		if err := os.Remove(stub); err != nil && !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTEMPTY) {
			return err
		}
	}
	return nil
}

// pluginServers reads the MCP entries of an AGY plugin folder. A plugin without
// a config has none. An unreadable config is an error, so takeover never drops
// servers that it could not read.
func pluginServers(dir string) (map[string]any, error) {
	path := filepath.Join(dir, "mcp_config.json")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc struct {
		Servers map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return doc.Servers, nil
}

func marked(v, p string, raw []byte) bool {
	if v == "codex" {
		d, e := parseCodex(string(raw))
		return e == nil && d.marked
	}
	var doc struct {
		Comment           string `json:"_comment"`
		Name, Description string
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	if filepath.Base(p) == "plugin.json" {
		return doc.Name == agyPluginName && doc.Description == "MCPScope managed per-repo MCP plugin"
	}
	return strings.HasPrefix(doc.Comment, marker+":")
}

func (r *reconciler) apply(v, key, p string, old, next []byte, rec receipt, force bool) error {
	status := "unchanged"
	if force || !bytes.Equal(old, next) {
		if err := r.stopped(); err != nil {
			return err
		}
		switch {
		case r.CheckOnly:
			status = "drift"
		case r.DryRun:
			status = "would_update"
		case next == nil:
			if err := os.Remove(p); err != nil {
				return err
			}
			status = "removed"
		default:
			if err := atomicWriteFile(p, next, 0600, r.stopped); err != nil {
				return err
			}
			status = "updated"
		}
	}
	if r.clean {
		delete(r.files, key)
	} else {
		if rec.SHA == "" && old != nil {
			rec.Preimage = digest(old)
		}
		rec.Path = p
		rec.Vendor = v
		rec.SHA = digest(next)
		rec.Marker = marker
		if v == "codex" {
			rec.Marker = codexOwnedMarkerPrefix
		}
		if filepath.Base(p) == "plugin.json" {
			rec.Marker = agyPluginName
		}
		if key != p {
			rec.Marker = "projects.mcpServers"
		}
		r.files[key] = rec
	}
	return r.action(v, p, status, "")
}

func (r *reconciler) servers(wt, v string) map[string]any {
	names, configs := enabledServersForVendor(r.m, r.repo, v)
	result := map[string]any{}
	httpEntry := func(endpoint string, includeWorktree bool) map[string]any {
		entry := map[string]any{"url": endpoint, "headers": map[string]string{"Authorization": "Bearer " + r.token}}
		if includeWorktree {
			entry["headers"].(map[string]string)["X-MCPScope-Worktree"] = wt
		}
		if v == "claude" {
			entry["type"] = "http"
		}
		return entry
	}
	if r.repo.GatewayEnabled() {
		result[manifest.GatewayServerName] = httpEntry(r.m.BrokerGatewayEndpointURL(r.slug), true)
	}
	for _, name := range names {
		srv := configs[name]
		entry := map[string]any{}
		if srv.Transport == "http" || srv.UsesDaemonStdio() {
			entry = httpEntry(r.m.BrokerRepoEndpointURL(r.slug, name, srv), srv.UsesDaemonStdio())
		} else {
			cmd, args, env := r.stdio(name, srv)
			entry["command"] = cmd
			entry["args"] = args
			if len(env) > 0 {
				entry["env"] = env
			}
		}
		result[name] = entry
	}
	if v == "opencode" {
		for name, entry := range result {
			result[name] = openCodeEntry(entry.(map[string]any))
		}
	}
	return result
}

// OpenCodeConfigRel is the project file MCPScope shares with the user. OpenCode
// 2 lets it override opencode.json, so the user's own file is never edited.
var OpenCodeConfigRel = filepath.Join(".opencode", "opencode.json")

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

func (r *reconciler) attachOpenCode(wt string) error {
	path := filepath.Join(wt, OpenCodeConfigRel)
	dir := filepath.Dir(path)
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		if r.clean {
			return nil
		}
		return r.action("opencode", dir, "refused_foreign", "not a physical directory")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	tracked, err := gitTracked(wt, OpenCodeConfigRel)
	if err != nil {
		return r.action("opencode", path, "refused_tracked", err.Error())
	}
	if tracked {
		if r.clean {
			return nil
		}
		return r.action("opencode", path, "refused_tracked", "git-tracked attachment")
	}
	if r.EnsureExclude && !r.DryRun && !r.CheckOnly && !r.clean {
		if err := r.ensureGitInfoExclude(wt, []string{"/" + filepath.ToSlash(OpenCodeConfigRel)}); err != nil {
			return err
		}
	}
	desired := map[string]any{}
	if !r.clean {
		desired = r.servers(wt, "opencode")
	}
	if err := r.reconcileShared(sharedJSON{
		vendor: "opencode", path: path, key: path, marker: marker,
		noun: "OpenCode config", entry: "server", object: []string{"mcp", "servers"},
		seed:     map[string]any{"$schema": "https://opencode.ai/config.json"},
		takeover: r.Takeover,
	}, desired); err != nil {
		return err
	}
	if r.clean {
		if err := os.Remove(dir); err != nil && !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTEMPTY) && !errors.Is(err, syscall.EEXIST) {
			return err
		}
	}
	return nil
}

func (r *reconciler) fallback(wt string) error {
	path := ClaudeConfigPath(r.ClaudeConfigDir)
	desired := map[string]any{}
	if !r.clean {
		desired = r.servers(wt, "claude")
	}
	return r.reconcileShared(sharedJSON{
		vendor: "claude", path: path, key: path + "#" + wt, marker: "projects.mcpServers",
		noun: "Claude settings", entry: "project entry", object: []string{"projects", wt, "mcpServers"},
	}, desired)
}

// sharedJSON names a JSON file that MCPScope edits together with its owner.
// Only the entries recorded in the receipt belong to MCPScope.
type sharedJSON struct {
	vendor, path, key, marker string
	noun, entry               string         // words for messages
	object                    []string       // path to the server object
	seed                      map[string]any // content of a file that MCPScope creates
	takeover                  bool           // replace an entry MCPScope does not own yet
}

func (r *reconciler) reconcileShared(t sharedJSON, desired map[string]any) error {
	path, key := t.path, t.key
	rec := r.files[key]
	if fi, e := os.Lstat(path); e == nil && !fi.Mode().IsRegular() {
		return r.action(t.vendor, path, "refused_foreign", "expected physical "+t.noun)
	}
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if old == nil && r.clean {
		delete(r.files, key)
		return nil
	}
	if old == nil && len(desired) == 0 {
		return r.action(t.vendor, path, "unchanged", "")
	}
	doc := map[string]any{}
	for k, v := range t.seed {
		if old == nil {
			doc[k] = v
		}
	}
	if old != nil {
		dec := json.NewDecoder(bytes.NewReader(old))
		dec.UseNumber()
		if !json.Valid(old) || dec.Decode(&doc) != nil || doc == nil {
			if t.seed != nil {
				return r.action(t.vendor, path, "refused_foreign", "not plain JSON, so MCPScope cannot edit it without losing comments")
			}
			return fmt.Errorf("invalid %s %s", t.noun, path)
		}
	}
	obj := doc
	for _, part := range t.object {
		if _, ok := obj[part]; !ok {
			obj[part] = map[string]any{}
		}
		sub, ok := obj[part].(map[string]any)
		if !ok {
			return fmt.Errorf("%s %s must be an object", t.noun, part)
		}
		obj = sub
	}
	if !t.takeover {
		for id, hash := range rec.Servers {
			if data, ok := obj[id]; ok {
				curNoEsc := digest(encodeNoEscape(data))
				curEsc := digest(encode(data))
				if curNoEsc != hash && curEsc != hash {
					return r.action(t.vendor, path, "refused_drift", "modified "+t.entry+" "+id)
				}
			}
		}
	}
	changed := false
	for id := range rec.Servers {
		if _, want := desired[id]; !want {
			if _, exists := obj[id]; exists {
				changed = true
			}
			delete(obj, id)
		}
	}
	nextServers := map[string]string{}
	for id, data := range desired {
		wantHash := digest(encodeNoEscape(data))
		if existing, exists := obj[id]; exists {
			if _, owned := rec.Servers[id]; !owned && !t.takeover {
				return r.action(t.vendor, path, "refused_foreign", t.entry+" "+id+" already exists")
			}
			if digest(encodeNoEscape(existing)) != wantHash {
				changed = true
			}
		} else {
			changed = true
		}
		obj[id] = data
		nextServers[id] = wantHash
	}
	rec.Servers = nextServers
	if !changed && (old != nil || r.clean) {
		if r.clean {
			delete(r.files, key)
		} else {
			rec.Path = path
			rec.Vendor = t.vendor
			if rec.SHA == "" && old != nil {
				rec.SHA = digest(old)
			}
			rec.Marker = t.marker
			r.files[key] = rec
		}
		return r.action(t.vendor, path, "unchanged", "")
	}
	if r.clean && t.seed != nil && onlySeedLeft(doc, t) {
		return r.apply(t.vendor, key, path, old, nil, rec, true)
	}
	return r.apply(t.vendor, key, path, old, encodeNoEscape(doc), rec, true)
}

// onlySeedLeft reports whether a shared file holds nothing but what MCPScope
// itself wrote when it created the file.
func onlySeedLeft(doc map[string]any, t sharedJSON) bool {
	for k, v := range doc {
		if want, ok := t.seed[k]; ok && v == want {
			continue
		}
		obj, ok := v.(map[string]any)
		if k != t.object[0] || !ok {
			return false
		}
		for _, part := range t.object[1:] {
			next, ok := obj[part].(map[string]any)
			if !ok || len(obj) != 1 {
				return false
			}
			obj = next
		}
		if len(obj) != 0 {
			return false
		}
	}
	return true
}

// LegacyFiles returns only recognized regular files, never traversing a
// symlinked directory. Unknown siblings are deliberately left in place.
func LegacyFiles(root string) (map[string]string, error) {
	base := filepath.Join(root, ".local", "mcpscope")
	result := map[string]string{}
	for _, name := range []string{"claude.mcp.json", "codex/config.toml", "agy/mcpscope-repo/plugin.json", "agy/mcpscope-repo/mcp_config.json"} {
		p := filepath.Join(base, name)
		real, err := filepath.EvalSymlinks(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if real != p || IsGitTracked(root, filepath.Join(".local", "mcpscope", name)) {
			continue
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if name == "codex/config.toml" && marked("codex", p, raw) || name != "codex/config.toml" && marked("claude", p, raw) {
			result[p] = digest(raw)
		}
	}
	// A legacy passthrough has no marker of its own. Only remove a
	// verified subset of the generated Claude document linked by this repo.
	claude := filepath.Join(base, "claude.mcp.json")
	if result[claude] != "" {
		pt := filepath.Join(base, "claude.passthrough.json")
		target, _ := filepath.EvalSymlinks(filepath.Join(root, ".mcp.json"))
		if real, e := filepath.EvalSymlinks(pt); e == nil && real == pt && target == claude && !IsGitTracked(root, ".local/mcpscope/claude.passthrough.json") {
			var doc struct {
				Servers map[string]any `json:"mcpServers"`
			}
			var entries map[string]any
			raw, err := os.ReadFile(pt)
			if err != nil {
				return nil, err
			}
			src, err := os.ReadFile(claude)
			if err != nil {
				return nil, err
			}
			if json.Unmarshal(src, &doc) == nil && json.Unmarshal(raw, &entries) == nil && entries != nil {
				matches := true
				for id, v := range entries {
					if !bytes.Equal(encode(v), encode(doc.Servers[id])) {
						matches = false
						break
					}
				}
				if matches {
					result[pt] = digest(raw)
				}
			}
		}
	}
	// The old AGY config lacked a marker. Require the managed sibling
	// metadata, exact directory link and a valid MCP document.
	plugin := filepath.Join(base, "agy", agyPluginName)
	if result[filepath.Join(plugin, "plugin.json")] != "" {
		link := filepath.Join(root, pluginDir)
		fi, e := os.Lstat(link)
		target, _ := filepath.EvalSymlinks(link)
		cfg := filepath.Join(plugin, "mcp_config.json")
		if e == nil && fi.Mode()&os.ModeSymlink != 0 && target == plugin && !IsGitTracked(root, ".local/mcpscope/agy/mcpscope-repo/mcp_config.json") {
			if real, e := filepath.EvalSymlinks(cfg); e == nil && real == cfg {
				var doc map[string]map[string]any
				if data, e := os.ReadFile(cfg); e == nil && json.Unmarshal(data, &doc) == nil && len(doc) == 1 && doc["mcpServers"] != nil {
					result[cfg] = digest(data)
				}
			}
		}
	}
	return result, nil
}

func RemoveLegacy(root string, files map[string]string) ([]string, error) {
	var removed []string
	for p, sum := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			return removed, err
		}
		if digest(data) != sum {
			return removed, fmt.Errorf("legacy file changed: %s", p)
		}
		if err := os.Remove(p); err != nil {
			return removed, err
		}
		removed = append(removed, p)
	}
	base := filepath.Join(root, ".local", "mcpscope")
	for _, rel := range []string{"agy/mcpscope-repo", "agy", "codex", "."} {
		p := filepath.Join(base, rel)
		if real, err := filepath.EvalSymlinks(p); err != nil || real != p {
			continue
		}
		if info, err := os.Stat(p); err != nil || !info.IsDir() {
			continue
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, syscall.ENOTEMPTY) {
			return removed, err
		}
	}
	return removed, nil
}
