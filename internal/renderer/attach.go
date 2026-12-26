package renderer

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// OpenCodeConfigRel is the project file MCPScope shares with the user. OpenCode
// 2 lets it override opencode.json, so the user's own file is never edited.
var OpenCodeConfigRel = filepath.Join(".opencode", "opencode.json")

const (
	pluginNote  = "MCPScope managed per-repo MCP plugin"
	b3PluginDir = ".agents/plugins/b3-repo-mcp"
)

// agyPlugin is the file that makes Antigravity load the config beside it.
var agyPlugin = map[string]string{"name": agyPluginName, "version": "0.3.0-dev", "description": pluginNote}

// Agents are the coding agents that MCPScope writes config files for.
var Agents = []string{"claude", "codex", "agy", "opencode"}

var (
	// agentFiles lists the files that MCPScope writes for an agent, below the folder of the
	// repository. The first one holds the servers.
	agentFiles = map[string][]string{
		"claude":   {".mcp.json"},
		"codex":    {".codex/config.toml"},
		"agy":      {pluginDir + "/mcp_config.json", pluginDir + "/plugin.json"},
		"opencode": {filepath.ToSlash(OpenCodeConfigRel)},
	}
)

// attach brings the config of one agent in one folder in line with the manifest, or takes
// MCPScope's entries out of it when the repository is cleaned.
func (r *reconciler) attach(wt, v string) (err error) {
	if r.clean {
		if path := r.moved(wt, v); path != "" {
			return r.cleanMoved(wt, v, path)
		}
	}
	if r.begins {
		return r.attachOnce(wt, v)
	}
	before := len(r.report.Actions)
	var committed []Action
	first := true
	err = Again(func() error {
		if !first {
			for _, a := range r.report.Actions[before:] {
				if a.changed() {
					committed = append(committed, a)
				}
			}
			r.report.Actions = r.report.Actions[:before]
			r.unlinked = false
			r.settleRetry(wt)
		} else if r.gitChanged(wt) {
			r.settleRetry(wt)
		}
		first = false
		return r.attachOnce(wt, v)
	})
	for _, a := range committed {
		if i := slices.IndexFunc(r.report.Actions[before:], func(b Action) bool { return b.Path == a.Path && b.Status == "unchanged" }); i >= 0 {
			r.report.Actions[before+i] = a
		} else if !slices.ContainsFunc(r.report.Actions[before:], func(b Action) bool { return b.Path == a.Path }) {
			r.report.Actions = append(r.report.Actions, a)
		}
	}
	if r.unlinked && r.files[filepath.Join(wt, agentFiles[v][0])].Gone != "" { // no file came in its place
		err = errors.Join(err, r.relink(v, wt))
	}
	return err
}

func (r *reconciler) attachOnce(wt, v string) error {
	switch v {
	case "claude":
		return r.attachClaude(wt)
	case "codex":
		return r.attachCodex(wt)
	case "agy":
		return r.attachAGY(wt)
	case "opencode":
		return r.attachOpenCode(wt)
	default:
		return fmt.Errorf("unsupported vendor %q", v)
	}
}

// place is what stands where the config of an agent belongs.
type place struct {
	link    bool   // a link that MCPScope may replace
	legacy  bool   // a link that an old version made
	tracked bool   // Git shares the file
	seen    string // why MCPScope cannot hide it: Git shares the file, a rule shows it, or see hidesOther
	blocked bool   // MCPScope must leave it alone, and the report says why if that matters
}

// forAllWork returns the config file that an agent uses in every folder, when it can also be the one of a repository.
func (o Options) forAllWork(v string) string {
	home, err := os.UserHomeDir()
	switch {
	case err != nil:
	case v == "codex":
		return filepath.Join(cmp.Or(o.CodexHome, os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex")), "config.toml")
	case v == "opencode":
		return filepath.Join(cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config")), "opencode", "opencode.json")
	}
	return ""
}

// look checks a place before anything is written. top is what a link can replace, below wt. part is
// what a link of an old version leads to.
func (r *reconciler) look(v, wt, top, part string) (at place, err error) {
	path := filepath.Join(wt, top)
	if r.lock != "" {
		// A switch to a branch that shares this file writes the file first and the index last.
		at.blocked = true
		return at, r.leave(v, wt, path, "refused_tracked", "Git is changing this folder at the moment. Try again when it has finished. If no Git command runs here, delete "+r.lock, "")
	}
	if !utf8.ValidString(wt) { // the name of a worktree. The receipts would have another one, and nothing would find the entries again
		at.blocked = true
		return at, r.leave(v, wt, path, "refused_foreign", "the path has bytes that are not UTF-8, so MCPScope cannot save it. Give the folder another name", "")
	}
	target, err := r.linkAt(v, wt, path)
	if err != nil {
		return at, err
	}
	if at.link = target != ""; at.link {
		at.legacy = part != "" && r.legacyTarget(path, target, part)
	}
	file, own := filepath.Join(wt, agentFiles[v][0]), r.forAllWork(v)
	if !at.link && !r.clean && own != "" && (SameFolder(file, own) || SameFolder(filepath.Dir(file), filepath.Dir(own))) {
		// Some people keep it in a repository, and have a link to it in their home folder.
		at.blocked = true
		return at, r.refuse(v, file, "refused_foreign", "the agent uses this file for all your work, so it cannot have the servers of one repository", r.withoutCommand(v))
	}
	git := r.askGit(wt)
	git.open.Wait()
	if at.tracked, err = git.shares(v), git.sharedErr; at.tracked {
		at.seen = trackedReason
	} else if err == nil && !r.clean {
		if at.seen, err = seenReason(git.seen[v]), git.seenErr; err == nil && at.seen == "" {
			at.seen = r.otherReason(wt, v)
		}
	}
	if err != nil {
		_, e := gitrepo.Locate(wt)
		if !errors.Is(e, gitrepo.ErrNotGit) && !errors.Is(e, os.ErrNotExist) {
			at.blocked = true
			return at, r.leave(v, wt, path, "refused_tracked", fmt.Sprintf(unknownReason, err), repairWorktree(wt))
		}
		if !r.clean { // else nothing is shared without Git
			at.blocked = true
			reason := "this folder is not a Git repository, so MCPScope cannot keep its access token out of Git"
			if other := (*gitrepo.Borrowed)(nil); errors.As(e, &other) {
				reason = fmt.Sprintf("the .git of this folder leads into the Git folder of %s, and MCPScope does not write into another repository", Tilde(other.Folder))
			}
			return at, r.refuse(v, path, "refused_no_git", reason, "")
		}
	}
	if at.link && !at.legacy && at.seen == "" && (r.clean || !r.Takeover) {
		at.blocked = true
		return at, r.leave(v, wt, path, "refused_foreign", "it is a link to "+target, r.takeoverCommand())
	}
	return at, nil
}

// seenReason says why MCPScope may not write its access token into the config of an agent in a folder,
// although Git does not share the file. why is the rule that shows it. See tellExposed for a file that has it.
func seenReason(why string) string {
	if why == "" {
		return ""
	}
	return "Git sees this file, because " + why + ", so MCPScope does not write its access token into it"
}

// ownText finds entries of MCPScope in a file that MCPScope cannot or must not edit.
var ownText = regexp.MustCompile(`//(?:127\.0\.0\.1|localhost|\[::1\])(?::\d+)?/mcp/[rs]/|"stdio-shim"`)

// HasToken reports whether a config file has entries of MCPScope, and with them its access token.
func HasToken(text []byte) bool { return ownText.Match(text) }

// HasOldKey reports whether a config file in a folder of a repository can have another access token than the one of
// now. Entries for local servers have none, and Claude Code's own settings hold those of many repositories. So only a
// check of the folder can say more.
func HasOldKey(m *manifest.Manifest, slug, dir string) bool {
	token, err := manifest.ReadLocalToken(manifest.DefaultStateDir(), m.Broker.LocalTokenFile)
	return err != nil || m.Repos[slug].ClaudeLocalFallback || slices.ContainsFunc(m.Repos[slug].Vendors, func(v string) bool {
		text, _ := os.ReadFile(filepath.Join(dir, agentFiles[v][0]))
		return ownText.Match(text) && !bytes.Contains(text, []byte(token))
	})
}

// leave refuses a place. While cleaning it does so only when entries of MCPScope stay there:
// a file without them is none of its business, unless it has the access token.
func (r *reconciler) leave(v, wt, path, status, reason, repair string) error {
	if r.clean {
		if file := ConfigFile(wt, v); !r.hasOwn(file) {
			text, _ := os.ReadFile(file)
			return r.tokenLeft(v, file, text, "")
		}
		reason, repair = reason+", so the entries of MCPScope stay in it", ""
		if shared := r.sharedToken(v, wt); shared != "" {
			err := r.refuse(v, path, status, shared, "")
			r.report.Actions[len(r.report.Actions)-1].Exposed = true
			return err
		}
	}
	return r.refuse(v, path, status, reason, repair)
}

// sharedToken says that a commit takes the access token along with a file that cleaning leaves alone, or "". When the
// last commit has the file, other people have it too, so it must not go out of Git.
func (r *reconciler) sharedToken(v, wt string) string {
	if r.lock != "" { // Git is just about to replace the file
		return ""
	}
	e := r.exposures(wt)[v]
	if len(e.added) == 0 {
		return ""
	}
	said := e.reason() + ", so the entries of MCPScope stay in it. Take them out before the next commit"
	if !e.committed && !e.unwatched {
		said += ", or take the file out of Git with: git -C " + ShellPath(wt) + " rm --cached -f " + strings.Join(e.added, " ")
	}
	return said
}

// attachClaude writes to the one of two places where Claude Code can have the servers, and then it empties the other
// one. The old place keeps them until the new one has them.
func (r *reconciler) attachClaude(wt string) error {
	at, err := r.look("claude", wt, ".mcp.json", "claude.mcp.json")
	if err != nil {
		return err
	}
	if at.blocked && !r.clean {
		return nil
	}
	settings := at.seen != "" && r.repo.ClaudeLocalFallback && !r.clean
	places := []func() error{
		func() error { return r.fallback(wt, settings) },
		func() error { return r.projectFile(wt, at, settings) },
	}
	if !settings {
		slices.Reverse(places)
	}
	before := len(r.report.Actions)
	if err := places[0](); err != nil || !r.clean && slices.ContainsFunc(r.report.Actions[before:], Action.refused) {
		return err
	}
	return places[1]()
}

// projectFile keeps the entries in .mcp.json, or takes them out when Claude Code has them in its own settings.
func (r *reconciler) projectFile(wt string, at place, settings bool) error {
	path := filepath.Join(wt, ".mcp.json")
	switch {
	case at.blocked || settings && (at.tracked || at.link && !at.legacy): // nothing of MCPScope is in it
		return nil
	case at.seen != "" && !settings:
		return r.leave("claude", wt, path, "refused_tracked", at.seen, r.adoptCommand("--claude-local-fallback"))
	}
	t := sharedJSON{
		vendor: "claude", wt: wt, path: path, key: path, object: []string{"mcpServers"}, marker: marker,
		first: [2]string{"_comment", ownNote}, note: true, removable: true, link: at.link,
	}
	if at.legacy {
		t.whole = true
		passed, ok, err := r.takeOver("claude", passthrough(path))
		if !ok {
			return err
		}
		t.passed = passed
	} else if at.link {
		t.target, t.effect = linkNote(path)
	}
	if settings { // Git sees this file too, so nothing of MCPScope may be in it any more
		t.moves = !r.Takeover
		out := *r
		out.clean, out.Takeover = true, false
		return out.reconcileShared(t, nil)
	}
	return r.reconcileShared(t, r.desired(wt, "claude"))
}

const (
	trackedReason      = "Git tracks this file, so MCPScope does not change it"
	unknownReason      = "Git did not say whether it shares this file (%v)"
	sharedPluginReason = "Git shares the plugin b3-repo-mcp of B3, which already gives Antigravity its servers, so MCPScope does not take its place"
)

func (r *reconciler) desired(wt, v string) map[string]any {
	if r.clean {
		return map[string]any{}
	}
	return r.servers(wt, v)
}

// fallbackPaths returns the files with Claude Code's own settings that need a look: the one of
// today when the repository uses it or did so before, and while cleaning also an earlier one,
// because CLAUDE_CONFIG_DIR can change.
func (r *reconciler) fallbackPaths(wt string, wanted bool) []string {
	today := ClaudeConfigPath(r.ClaudeConfigDir)
	var paths []string
	for _, key := range sortedKeys(r.files) {
		if path, dir, settings := r.files[key].split(key); settings && dir == wt && (r.clean || path == today) {
			paths = append(paths, path)
		}
	}
	if !slices.Contains(paths, today) && (wanted || r.clean && r.inClaudeSettings(wt)) {
		paths = append(paths, today)
	}
	return paths
}

// fallback keeps the entries for one folder in Claude Code's own settings, for a repository
// that shares its .mcp.json in Git, or takes them out. Some people have these settings in a repository
// too, with a link to them in the home folder.
func (r *reconciler) fallback(wt string, wanted bool) error {
	desired := map[string]any{}
	if wanted {
		desired = r.servers(wt, "claude")
	}
	for _, path := range r.fallbackPaths(wt, wanted) {
		if err := r.fallbackOne(wt, path, wanted, desired); err != nil {
			return err
		}
	}
	return nil
}

func (r *reconciler) fallbackOne(wt, path string, wanted bool, desired map[string]any) error {
	key := settingsKey(path, wt)
	before := len(r.report.Actions)
	first := true
	return Again(func() error {
		if !first {
			r.report.Actions = r.report.Actions[:before]
		}
		target, resErr := ResolveTarget(path)
		if resErr != nil {
			first = false
			if !wanted && !r.hasFallbackEntries(path, key, wt) {
				if !r.DryRun && !r.CheckOnly {
					delete(r.files, key)
				}
				return nil
			}
			reason := fmt.Sprintf(unknownReason, resErr)
			if !wanted {
				reason += ", so the entries of MCPScope stay in it"
			}
			return r.refuse("claude", path, "refused_tracked", reason, "")
		}
		base, rel, baseErr := ExistingBase(target)
		if baseErr != nil {
			first = false
			if !wanted && !r.hasFallbackEntries(target, key, wt) {
				if !r.DryRun && !r.CheckOnly {
					delete(r.files, key)
				}
				return nil
			}
			reason := fmt.Sprintf(unknownReason, baseErr)
			if !wanted {
				reason += ", so the entries of MCPScope stay in it"
			}
			return r.refuse("claude", target, "refused_tracked", reason, "")
		}
		if !r.DryRun && !r.CheckOnly {
			var lock string
			if first {
				lock = gitrepo.Settled(base, time.Second)
			} else {
				lock = gitrepo.WaitLock(base, time.Second)
			}
			if lock != "" {
				first = false
				if !wanted && !r.hasFallbackEntries(target, key, wt) {
					delete(r.files, key)
					return nil
				}
				reason := "Git is changing this folder at the moment. Try again when it has finished. If no Git command runs here, delete " + lock
				if !wanted {
					reason += ", so the entries of MCPScope stay in it"
				}
				return r.refuse("claude", target, "refused_tracked", reason, "")
			}
		}
		watch := gitrepo.WatchIndex(base)
		why := WhyShared(target)
		first = false
		if wanted {
			if why == openReason {
				return r.refuse("claude", target, "refused_tracked", why, hideCommand(base, ".gitignore", rel))
			} else if why != "" {
				return r.refuse("claude", target, "refused_tracked", why, r.withoutCommand("claude"))
			}
		} else if why != "" && why != openReason {
			if !r.hasFallbackEntries(target, key, wt) {
				if !r.DryRun && !r.CheckOnly {
					delete(r.files, key)
				}
				return nil
			}
			reason := why + ", so the entries of MCPScope stay in it"
			err := r.refuse("claude", target, "refused_tracked", reason, "")
			if text, readErr := os.ReadFile(target); readErr == nil && HasToken(text) && why == trackedReason {
				r.report.Actions[len(r.report.Actions)-1].Exposed = true
			}
			return err
		}
		out := *r
		prevReady := r.Ready
		out.Ready = func() error {
			if watch.Changed() {
				return ErrFileChanged
			}
			if prevReady != nil {
				return prevReady()
			}
			return nil
		}
		return out.reconcileShared(sharedJSON{
			vendor: "claude", wt: wt, path: target, key: key,
			object: receipt{Vendor: "claude"}.object(wt), marker: "projects.mcpServers",
		}, desired)
	})
}

func (r *reconciler) hasFallbackEntries(target, key, wt string) bool {
	raw, err := readFile(target)
	if err != nil || len(raw) == 0 {
		return false
	}
	doc, err := ParseJSON(raw)
	if err != nil {
		_, wrote := r.files[key]
		return wrote || ownText.Match(raw)
	}
	names, values, err := doc.Entries("projects", wt, "mcpServers")
	if err != nil {
		_, wrote := r.files[key]
		return wrote || ownText.Match(raw)
	}
	if len(names) == 0 {
		return false
	}
	rec := r.files[key]
	for _, name := range names {
		if _, known := rec.Servers[name]; known || ownText.Match(values[name]) || slices.Contains(rec.Had, name) {
			return true
		}
	}
	return false
}

func (r *reconciler) attachOpenCode(wt string) error {
	path := filepath.Join(wt, OpenCodeConfigRel)
	dir := filepath.Dir(path)
	if ok, err := r.realFolder("opencode", wt, dir); !ok {
		return err
	}
	at, err := r.look("opencode", wt, filepath.ToSlash(OpenCodeConfigRel), "")
	if err != nil || at.blocked {
		return err
	}
	if at.seen != "" {
		return r.leave("opencode", wt, path, "refused_tracked", at.seen, r.withoutCommand("opencode"))
	}
	before := len(r.report.Actions)
	t := sharedJSON{
		vendor: "opencode", wt: wt, path: path, key: path, object: []string{"mcp", "servers"}, marker: marker,
		first: [2]string{"$schema", "https://opencode.ai/config.json"}, removable: true, link: at.link,
	}
	if at.link {
		t.target, t.effect = linkNote(path)
	}
	err = r.reconcileShared(t, r.desired(wt, "opencode"))
	if removed := func(a Action) bool { return a.Status == "removed" }; err != nil || !slices.ContainsFunc(r.report.Actions[before:], removed) {
		return err
	}
	return removeEmpty(dir)
}

// realFolder makes sure that a path is a folder of the repository itself and not a link that
// leads somewhere else. A missing folder is fine.
func (r *reconciler) realFolder(v, wt, path string) (bool, error) {
	fi, err := os.Lstat(path)
	if os.IsNotExist(err) || err == nil && fi.IsDir() {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return false, r.leave(v, wt, path, "refused_foreign", "it is a file, and a folder has to be here", "mv -n "+ShellPath(path)+" "+ShellPath(path+"-old"))
	}
	return false, r.leave(v, wt, path, "refused_foreign", "it is not a folder of its own, and MCPScope does not write through a link", r.withoutCommand(v))
}

func (r *reconciler) attachAGY(wt string) error {
	for _, parent := range []string{".agents", ".agents/plugins"} {
		if ok, err := r.realFolder("agy", wt, filepath.Join(wt, parent)); !ok {
			return err
		}
	}
	dir := filepath.Join(wt, pluginDir)
	at, err := r.look("agy", wt, pluginDir, "agy/"+agyPluginName)
	if err != nil || at.blocked {
		return err
	}
	if at.seen != "" {
		return r.leave("agy", wt, dir, "refused_tracked", at.seen, r.withoutCommand("agy"))
	}
	b3Plugin := filepath.Join(wt, b3PluginDir)
	_, err = os.Lstat(b3Plugin)
	replaced := err == nil && !r.clean
	switch {
	case err != nil && !os.IsNotExist(err):
		return err
	case replaced && IsGitTracked(wt, b3PluginDir):
		return r.refuse("agy", b3Plugin, "refused_tracked", sharedPluginReason, r.withoutCommand("agy"))
	case replaced && !r.Takeover:
		return r.refuse("agy", dir, "refused_foreign", "the plugin b3-repo-mcp of B3 already gives Antigravity its servers", r.takeoverCommand())
	}
	if !at.link {
		if ok, err := r.realFolder("agy", wt, dir); !ok {
			return err
		}
	}
	config, meta := filepath.Join(dir, "mcp_config.json"), filepath.Join(dir, "plugin.json")
	if at.link && r.clean { // an old version made it, and everything behind it
		delete(r.files, config)
		delete(r.files, meta)
		return r.removeLink("agy", wt, dir)
	}
	plugin, ok, err := r.lookAtPlugin(meta, at.link)
	if err != nil || !ok {
		return err
	}
	t := sharedJSON{
		vendor: "agy", wt: wt, path: config, key: config, object: []string{"mcpServers"}, marker: marker,
		first: [2]string{"_comment", ownNote}, note: true, removable: true, whole: at.legacy,
	}
	if at.link {
		if t.linkedDir = dir; !at.legacy {
			t.target, t.effect = linkNote(dir, "mcp_config.json", "plugin.json")
		}
	}
	if replaced {
		extra, ok, err := r.takeOver("agy", filepath.Join(b3Plugin, "mcp_config.json"), "mcpServers")
		if !ok {
			return err
		}
		t.extra = extra
		t.effect = sentence(t.effect, replacedPlugin(b3Plugin))
	}
	before, desired := len(r.report.Actions), r.desired(wt, "agy")
	if err := r.reconcileShared(t, desired); err != nil {
		return err
	}
	if slices.ContainsFunc(r.report.Actions[before:], Action.refused) {
		return nil
	}
	if r.clean {
		return r.cleanPlugin(plugin, meta, config)
	}
	if len(desired) == 0 && r.files[config].SHA == "" {
		return nil // no servers, so there is no plugin to load
	}
	next := plugin
	if next == nil || !marked("agy", meta, plugin) {
		next = encode(agyPlugin)
	}
	rec := r.files[meta]
	rec.Marker = agyPluginName
	if err := r.apply("agy", meta, meta, plugin, next, rec, false, ""); err != nil || !replaced || r.DryRun || r.CheckOnly {
		return err
	}
	sum, err := TreeDigest(b3Plugin)
	if err != nil {
		return err
	}
	return r.writing(Write{Agent: "agy", Path: b3Plugin}, func() error {
		return RemoveFolder(b3Plugin, func(folder string) error {
			if r.gitChanged(wt) {
				return ErrFileChanged
			}
			if now, err := TreeDigest(folder); err != nil || now != sum { // the backup does not have that
				return errors.Join(ErrFileChanged, err)
			}
			return nil
		})
	})
}

// replacedPlugin says what goes away with the plugin of B3.
func replacedPlugin(dir string) string {
	note := "it takes the place of the plugin b3-repo-mcp of B3, "
	if target, err := os.Readlink(dir); err == nil {
		return note + "a link to " + Tilde(target) + " that goes away"
	}
	if others := otherFiles(dir, "mcp_config.json", "plugin.json"); others != "" {
		return note + "a folder that goes away with its other files: " + others
	}
	return note + "a folder that goes away"
}

// lookAtPlugin reads the file that makes Antigravity load the config beside it. It is not ok
// when somebody else wrote that file. Behind a link that goes away, there is none yet.
func (r *reconciler) lookAtPlugin(path string, link bool) (text []byte, ok bool, err error) {
	if link {
		return nil, true, nil
	}
	if text, err = readFile(path); err != nil {
		return nil, false, r.unreadable("agy", path, err)
	}
	if _, err := os.Readlink(path); err == nil && text == nil && !r.clean {
		return nil, false, r.refuse("agy", path, "refused_foreign", "it is not a regular file", r.withoutCommand("agy"))
	}
	rec := r.files[path]
	if len(text) == 0 || marked("agy", path, text) || rec.isOf(text) || r.Takeover || r.clean {
		return text, true, nil
	}
	if rec.SHA != "" {
		return nil, false, r.refuse("agy", path, "refused_drift", "somebody changed the file after MCPScope wrote it", r.takeoverCommand())
	}
	return nil, false, r.refuse("agy", path, "refused_foreign", "MCPScope did not write this file", r.takeoverCommand())
}

// cleanPlugin removes the plugin file, unless the owner's servers beside it still need it.
func (r *reconciler) cleanPlugin(text []byte, path, config string) error {
	rec := r.files[path]
	delete(r.files, path)
	if text != nil && (marked("agy", path, text) || rec.isOf(text)) {
		if left, err := readFile(config); err != nil && !errors.Is(err, syscall.EISDIR) {
			return err
		} else if left != nil && r.emptied != config {
			return r.action("agy", path, "kept", "your own servers in "+filepath.Base(config)+" need it")
		}
		if err := r.apply("agy", path, path, text, nil, rec, false, ""); err != nil {
			return err
		}
	}
	dir := filepath.Dir(path)
	if _, err := os.Lstat(dir); err != nil || r.DryRun || r.CheckOnly {
		return nil
	}
	return removeEmpty(dir, filepath.Dir(dir), filepath.Dir(filepath.Dir(dir)))
}

func (r *reconciler) attachCodex(wt string) error {
	dir := filepath.Join(wt, ".codex")
	path := filepath.Join(dir, "config.toml")
	at, err := r.look("codex", wt, ".codex", "codex")
	if err != nil || at.blocked {
		return err
	}
	if at.seen != "" {
		return r.leave("codex", wt, path, "refused_tracked", at.seen, r.withoutCommand("codex"))
	}
	if !at.link {
		if ok, err := r.realFolder("codex", wt, dir); !ok {
			return err
		}
	}
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return r.leave("codex", wt, path, "refused_foreign", "it is not a regular file", r.withoutCommand("codex"))
	}
	old, err := readFile(path)
	if err != nil {
		return r.unreadable("codex", path, err)
	}
	if old == nil && r.clean {
		rec := r.files[path]
		delete(r.files, path)
		return r.reportLink("codex", path, rec.Link)
	}
	if scanner.DetectForeignManager(path, "", string(old)) == "b3" && !r.Takeover && !r.clean {
		return r.refuse("codex", path, "refused_foreign", "B3 manages this file", r.takeoverCommand())
	}
	doc, err := parseCodex(string(old))
	if err != nil {
		return r.leave("codex", wt, path, "refused_foreign", "MCPScope cannot edit it safely ("+err.Error()+")", r.withoutCommand("codex"))
	}
	rec := r.files[path]
	rec.Marker = codexOwnedMarkerPrefix
	names, servers := enabledServersForVendor(r.m, r.repo, "codex")
	if at.legacy {
		doc.giveBack()
	}
	doc.on = r.turnOn(doc, wt, names, servers)
	changed, kept, stays := r.claimTables(&doc, rec, sharedJSON{vendor: "codex", wt: wt, whole: at.legacy})
	if len(changed) > 0 {
		return r.refuseEntries("codex", wt, path, "refused_drift", changed, doc.table(manifest.GatewayServerName))
	}
	note := sentence(keptNote(kept), r.lostNote(sortedKeys(doc.serverHashes(doc.owned))))
	late, was := r.lateAnswers(doc, rec), rec.Servers
	maps.Copy(doc.owned, late)
	if at.link && !at.legacy {
		target, effect := linkNote(dir, "config.toml")
		rec.Link, note = target, sentence(note, effect)
	}
	var next []byte
	if r.clean {
		// A file that MCPScope did not make stays, also when nothing is left in it.
		if rest := doc.without(doc.owned); strings.TrimSpace(strings.TrimPrefix(rest, scanner.ByteOrderMark)) != "" || !doc.marked && len(doc.owned) == 0 || rec.Preimage != "" {
			next = []byte(rest)
		}
	} else {
		if foreign := doc.unowned(append(names, r.gatewayName()...)); len(foreign) > 0 {
			return r.refuseEntries("codex", wt, path, "refused_foreign", foreign, doc.table(manifest.GatewayServerName))
		}
		if len(names)+len(r.gatewayName())+len(doc.owned) == 0 && !doc.marked {
			r.stay("codex", path, stays, &rec, was)
			return r.action("codex", path, "unchanged", "") // nothing to add, nothing to take out
		}
		next = []byte(doc.render(r, wt, names, servers))
		written, err := parseCodex(string(next))
		if err != nil {
			return err
		}
		if was, _ := parseCodex(string(old)); was.marked && !r.Takeover && was.sameServers(written) {
			next = old // only the order differs, because the owner added something behind our tables
		}
		stays := func(id string, _ bool) bool { return written.owned[id] }
		maps.DeleteFunc(late, stays)
		note = sentence(note, lateNote(late))
		for _, id := range slices.Concat(rec.Had, sortedKeys(rec.Servers)) {
			doc.owned[id] = true
		}
		maps.DeleteFunc(doc.owned, stays)
		rec.Had = sortedKeys(doc.owned)
		rec.Servers, rec.Passthrough = written.serverHashes(written.owned), written.others()
		if err := r.hide(wt, "codex"); err != nil {
			return err
		}
	}
	r.stay("codex", path, stays, &rec, was)
	if at.link {
		if next == nil && r.clean {
			delete(r.files, path)
			return r.removeLink("codex", wt, dir)
		}
		if ok, err := r.unlink("codex", wt, dir); !ok {
			return err
		}
		old = nil
	}
	if err := r.apply("codex", path, path, old, next, rec, false, sentence(note, r.offNote(doc.taken))); err != nil {
		return err
	}
	if next == nil && !r.DryRun && !r.CheckOnly {
		if err := removeEmpty(dir); err != nil {
			return err
		}
	}
	return r.reportLink("codex", path, rec.Link)
}

// claimTables decides which tables of a Codex config are MCPScope's: see author. The marker line only says into which ones
// it wrote. It returns the ones that somebody changed, so that MCPScope must not write them, and those that are somebody
// else's now, because they no longer lead to MCPScope and it does not need them. stays are those of them that Codex still
// starts: see starts.
func (r *reconciler) claimTables(d *tomlDoc, rec receipt, t sharedJSON) (refused, kept, stays []string) {
	hashes, served := d.serverHashes(nil), r.served("codex")
	wanted, _ := enabledServersForVendor(r.m, r.repo, "codex")
	wanted = append(wanted, r.gatewayName()...)
	for _, id := range sortedKeys(hashes) {
		table := d.table(id)
		here := pointsHere(r.m, id, table) || r.clean && leadsHere(table)
		file := t
		file.unknown, file.whole = d.owned[id], t.whole && d.owned[id]
		author := r.author(file, rec, nil, id, fileEntry{table, d.noted(id), []string{hashes[id]}})
		if author == changed && !rec.Joined && notedElsewhere(r.StateDir, ConfigFile(t.wt, "codex"), id, hashes[id]) {
			author = ours
		}
		if author == ours && !slices.Contains(wanted, id) && !offInCodex(r.m, r.repo, id) && d.setsTools(id) {
			author = changed // and that would go away with the entry
		}
		switch d.owned[id] = false; {
		case author == ours, r.Takeover && served[id], here && (r.clean || r.Takeover):
			d.owned[id] = true
			if author != ours && !leadsHere(table) {
				d.taken = append(d.taken, id)
			}
		case author == theirs:
		case !r.clean && (here || slices.Contains(wanted, id)):
			refused = append(refused, id)
		case r.starts("codex", t.wt, id, table):
			stays = append(stays, id)
		default:
			kept = append(kept, id)
		}
	}
	maps.DeleteFunc(d.owned, func(_ string, own bool) bool { return !own })
	for id := range r.repo.Servers {
		// A new file needs the table of a command that is off too: see tomlDoc.render.
		if _, there := hashes[id]; !there && !r.clean && offInCodex(r.m, r.repo, id) {
			d.owned[id] = true
		}
	}
	if r.Takeover {
		d.removeB3Markers()
	}
	return refused, kept, stays
}

func (r *reconciler) gatewayName() []string {
	if r.repo.GatewayEnabled() {
		return []string{manifest.GatewayServerName}
	}
	return nil
}

// unlink removes a linked folder, so that a real one can take its place. Git says only then whether it
// sees the files there. Until the file is there the receipt says where the link led, and attach puts it back.
func (r *reconciler) unlink(v, wt, dir string) (ok bool, err error) {
	if r.DryRun || r.CheckOnly {
		return true, nil
	}
	if r.gitChanged(wt) {
		return false, ErrFileChanged
	}
	key := filepath.Join(wt, agentFiles[v][0])
	rec := r.files[key]
	rec.Path, rec.Vendor = key, v
	if rec.Gone, err = os.Readlink(dir); err == nil {
		r.files[key] = rec
		err = r.noted()
	}
	if err == nil {
		err = r.writing(Write{Agent: v, Path: dir}, func() error {
			if r.gitChanged(wt) {
				return ErrFileChanged
			}
			return os.Remove(dir)
		})
	}
	if err != nil {
		return false, err
	}
	r.unlinked = true
	seen, _, err := seenByGit(wt)
	if err == nil && seen[v] != "" {
		return false, r.refuse(v, dir, "refused_tracked", seenReason(seen[v]), r.withoutCommand(v))
	}
	return err == nil, err
}

// linkAt returns where the link at a place leads, or "". When somebody killed a command after it took the link
// away, the servers behind it would be gone for the agent, so it comes back first.
func (r *reconciler) linkAt(v, wt, path string) (target string, err error) {
	target, _ = os.Readlink(path)
	key := filepath.Join(wt, agentFiles[v][0])
	rec := r.files[key]
	gone, status := rec.Gone, "updated"
	if gone == "" {
		return target, nil
	}
	rec.Gone = ""
	_, removed := os.Stat(wt)
	switch entries, err := os.ReadDir(path); {
	case target != "", errors.Is(removed, os.ErrNotExist): // it is there, or the whole worktree is gone
		r.files[key] = rec
		return target, nil
	case len(entries) > 0 || err != nil && !errors.Is(err, os.ErrNotExist): // the owner made something new there
		rec.Link = gone
		r.files[key] = rec
		return "", r.action(v, path, "replaced_link", replacedLink(gone))
	case r.CheckOnly:
		status = "drift"
	case r.DryRun:
		status = "would_update"
	default:
		if err := r.stopped(); err != nil {
			return "", err
		}
		if _, locErr := gitrepo.Locate(wt); !gitrepo.IsOutside(locErr) {
			git := r.askGit(wt)
			git.open.Wait()
			if git.sharedErr != nil || git.shares(v) {
				return "", nil
			}
		}
		if err := r.relink(v, wt); err != nil {
			return "", err
		}
	}
	return gone, r.action(v, path, status, "a command that was stopped had taken the link to "+Tilde(gone)+" away, so it comes back")
}

// relink puts a link back that unlink removed. Only an empty folder goes away for it, and Git can have removed the empty
// ones around it since then.
func (r *reconciler) relink(v, wt string) error {
	key := filepath.Join(wt, agentFiles[v][0])
	rec, link := r.files[key], filepath.Dir(key)
	err := r.writing(Write{Agent: v, Path: link, Link: rec.Gone}, func() error {
		if r.gitChanged(wt) {
			return ErrFileChanged
		}
		_ = syscall.Rmdir(link)
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		return os.Symlink(rec.Gone, link)
	})
	if err != nil {
		return FileError(link, err)
	}
	rec.Gone = ""
	r.files[key] = rec
	return nil
}

// removeLink removes a link that an old version made.
func (r *reconciler) removeLink(v, wt, path string) error {
	if r.DryRun || r.CheckOnly {
		return r.action(v, path, "would_update", "")
	}
	if err := r.writing(Write{Agent: v, Path: path}, func() error {
		if r.gitChanged(wt) {
			return ErrFileChanged
		}
		return os.Remove(path)
	}); err != nil {
		return err
	}
	return r.action(v, path, "removed", "")
}

func readFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	return raw, err
}
