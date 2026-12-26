package renderer

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
)

// ConfigFile returns the file with the servers of an agent in a folder.
func ConfigFile(dir, agent string) string {
	return filepath.Join(dir, filepath.FromSlash(agentFiles[agent][0]))
}

// moved returns where the config file of an agent is now, when its owner put it into another place after
// MCPScope wrote into it, and made a link to it. MCPScope writes nothing through such a link. But its own
// entries, with the access token, still have to leave the file one day, and nobody else takes them out. It
// returns "" for every other file, and when somebody else needs this one: Git shares it, or it is the config
// of another folder too that stays connected. Then the entries stay, and the report says so.
func (r *reconciler) moved(wt, v string) string {
	key := ConfigFile(wt, v)
	if _, wrote := r.files[key]; !wrote || !r.hasOwn(key) || r.lock != "" {
		return ""
	}
	path := realFile(key)
	if path == ConfigFile(realFile(wt), v) || filepath.Ext(path) != filepath.Ext(key) || r.oldFile(key, path) {
		return ""
	}
	if why := WhyShared(path); why != "" && why != openReason { // where Git only sees the file, an entry can still leave it
		return ""
	}
	for _, slug := range sortedKeys(r.m.Repos) {
		for _, dir := range Folders(r.m, slug) {
			for _, agent := range Agents {
				leaves := slug == r.slug && slices.Contains(r.agents, agent) && !r.leaves(dir, agent)
				if !leaves && realFile(ConfigFile(dir, agent)) == path {
					return ""
				}
			}
		}
	}
	return path
}

// WhyShared says why MCPScope keeps its access token out of a file that can be in a repository of its owner: Git shares it
// there, or does not say so. A file that is in no repository is shared by nobody.
func WhyShared(path string) string {
	dir := filepath.Dir(path)
	var other *gitrepo.Borrowed // Git works in such a folder too
	if _, err := gitrepo.Locate(dir); errors.Is(err, gitrepo.ErrNotGit) && !errors.As(err, &other) || errors.Is(err, os.ErrNotExist) {
		return ""
	}
	tracked, err := GitTracked(dir, filepath.Base(path))
	switch {
	case err != nil:
		return fmt.Sprintf(unknownReason, err)
	case tracked:
		return trackedReason
	}
	// The file may not be there yet, so ask about its name. The answer 1 means that Git would see it.
	var exit *exec.ExitError
	if err = gitrepo.Command(dir, "check-ignore", "-q", "--", filepath.Base(path)).Run(); errors.As(err, &exit) && exit.ExitCode() == 1 {
		return openReason
	} else if err != nil {
		return fmt.Sprintf(unknownReason, err)
	}
	return ""
}

var openReason = seenReason("nothing hides it there")

// hideCommand returns the command that hides some files below a folder from Git, and from everybody else who reads the
// rules in file.
func hideCommand(dir, file string, names ...string) string {
	command := "printf '%s\\n'"
	for _, name := range names {
		command += " " + ShellPath("/"+asPattern.Replace(name))
	}
	return command + " >> " + ShellPath(filepath.Join(dir, file))
}

// hasOwn reports whether a config file of the repository has entries of MCPScope. An entry that is a plain
// command does not show whose it is, so there the receipt has to tell.
func (r *reconciler) hasOwn(path string) bool {
	text, _ := os.ReadFile(path)
	return ownText.Match(text) || len(r.files[path].fit(path)) > 0
}

// forgetReplaced drops the records of files that a clean left alone because the owner has a link there now, when
// nothing of MCPScope is behind it. Such a record says nothing true any more.
func (r *reconciler) forgetReplaced() {
	maps.DeleteFunc(r.files, func(key string, rec receipt) bool {
		dir := rec.folder(key)
		if dir == "" || !strings.HasPrefix(key, dir+"/") || !slices.Contains(r.agents, rec.Vendor) || r.leaves(dir, rec.Vendor) {
			return false // Claude Code's own settings are not in the folder
		}
		for at := key; at != dir; at = filepath.Dir(at) {
			if _, err := os.Readlink(at); err == nil {
				return !r.hasOwn(key)
			}
		}
		return false
	})
}

// oldFile reports whether a link leads to a file that an old version of MCPScope made.
func (r *reconciler) oldFile(link, path string) bool {
	for _, part := range []string{"claude.mcp.json", "codex/config.toml", "agy/" + agyPluginName + "/mcp_config.json"} {
		if r.legacyTarget(link, path, part) {
			return true
		}
	}
	return false
}

// cleanMoved takes the entries of MCPScope out of such a file. The file stays, whatever is left in it. Its
// place can be read only, and that is no reason to stop.
func (r *reconciler) cleanMoved(wt, v, path string) error {
	key := ConfigFile(wt, v)
	rec := r.files[key]
	rec.Link = "" // the link of today is another one
	r.files[key] = rec
	first := true
	err := Again(func() error {
		target := realFile(key)
		if target == ConfigFile(realFile(wt), v) || filepath.Ext(target) != filepath.Ext(key) || r.oldFile(key, target) {
			return errors.New("the link changed during cleanup")
		}
		dir := filepath.Dir(target)
		if !r.DryRun && !r.CheckOnly {
			var lock string
			if first {
				lock = gitrepo.Settled(dir, time.Second)
			} else {
				lock = gitrepo.WaitLock(dir, time.Second)
			}
			if lock != "" {
				first = false
				return fmt.Errorf("Git is changing this folder at the moment. If no Git command runs here, delete %s", lock)
			}
		}
		watch := gitrepo.WatchIndex(dir)
		if why := WhyShared(target); why != "" && why != openReason {
			first = false
			return errors.New(why)
		}
		first = false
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
		if v == "codex" {
			return out.cleanMovedCodex(wt, v, key, target)
		}
		return out.cleanMovedJSON(wt, v, key, target)
	})
	if err != nil {
		return r.leave(v, wt, key, "refused_foreign", err.Error(), "")
	}
	switch v {
	case "agy":
		plugin := filepath.Join(filepath.Dir(key), "plugin.json")
		delete(r.files, plugin)
		if text, _ := os.ReadFile(plugin); marked("agy", plugin, text) {
			return r.action("agy", plugin, "kept", "your own servers in "+filepath.Base(key)+" need it")
		}
	case "claude":
		return r.fallback(wt, false)
	}
	return nil
}

func (r *reconciler) cleanMovedJSON(wt, v, key, path string) error {
	t := sharedJSON{
		vendor: v, wt: wt, path: path, key: key, object: []string{"mcpServers"}, marker: marker,
		first: [2]string{"_comment", ownNote}, note: v != "opencode",
	}
	if v == "opencode" {
		t.object = []string{"mcp", "servers"}
	}
	return r.reconcileShared(t, nil)
}

func (r *reconciler) cleanMovedCodex(wt, v, key, path string) error {
	old, err := readFile(path)
	if err != nil {
		return err
	}
	doc, err := parseCodex(string(old))
	if err != nil {
		return fmt.Errorf("MCPScope cannot edit it safely (%w)", err)
	}
	rec := r.files[key]
	_, kept, stays := r.claimTables(&doc, rec, sharedJSON{vendor: v, wt: wt})
	r.stay(v, path, stays, &rec, rec.Servers)
	return r.apply(v, key, path, old, []byte(doc.without(doc.owned)), rec, false, keptNote(kept))
}
