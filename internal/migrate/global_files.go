package migrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// Kept separately from the portable manifest: an entry that the user
// explicitly replaced can contain private values. Never include this record
// or any raw configuration in a preview, a status response or an error.
type personalRecord struct {
	ProjectOrder   map[string][]string          `json:"project_order,omitempty"`
	ProjectAnswers map[string]map[string]string `json:"project_answers,omitempty"`
	Server         string                       `json:"server"`
	Entries        []personalEntry              `json:"entries"`
}

type personalEntry struct {
	Agent    string `json:"agent"`
	Path     string `json:"path"`
	Target   string `json:"target"`
	Sum      string `json:"sha256"`
	Previous string `json:"previous,omitempty"`
	Created  bool   `json:"created,omitempty"`
	Groups   int    `json:"groups,omitempty"`
	Mode     uint32 `json:"mode,omitempty"`

	// Facts about this review only. Sum remains the last managed entry
	// throughout the preview. Check the exact reviewed value again on write.
	active, shared bool
	expected       string
}

func personalRecordPath(state, name string) string {
	return filepath.Join(state, "state", "global", digest([]byte(name))+".json")
}

func personalRef(agent, name string) EntryRef {
	group := []string{"mcpServers"}
	switch agent {
	case "opencode":
		group = []string{"mcp", "servers"}
	case "codex":
		group = []string{"mcp_servers"}
	}
	return EntryRef{Object: group, Name: name}
}

func (e personalEntry) guard() (func() error, error) {
	target, err := renderer.ResolveTarget(e.Path)
	if err != nil || target != e.Target {
		return nil, errors.New("The location of this file changed. Review the settings again.")
	}
	base, _, err := renderer.ExistingBase(target)
	if err != nil {
		return nil, err
	}
	watch := gitrepo.WatchIndex(base)
	check := func() error {
		if dest, err := renderer.ResolveTarget(e.Path); err != nil || dest != target || watch.Changed() {
			return renderer.ErrFileChanged
		}
		if why := renderer.WhyShared(e.Path); why != "" {
			return errors.New(why)
		}
		return nil
	}
	return check, check()
}

// A higher priority setting can shadow the entry or mix incompatible
// transports in Codex. Never remove one from a profile as a side effect.
func shadowingSettings(agent, path, name string) (string, error) {
	home, _ := os.UserHomeDir()
	var candidates []string
	switch agent {
	case "codex":
		children, err := os.ReadDir(filepath.Dir(path))
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		for _, child := range children {
			if strings.HasSuffix(child.Name(), ".config.toml") {
				candidates = append(candidates, filepath.Join(filepath.Dir(path), child.Name()))
			}
		}
	case "opencode":
		candidates = []string{path + "c", filepath.Join(home, ".opencode", "opencode.json"), filepath.Join(home, ".opencode", "opencode.jsonc")}
	case "agy":
		if _, err := os.Stat(filepath.Join(home, ".gemini/config/.migrated")); os.IsNotExist(err) {
			for _, dir := range []string{"antigravity-cli", "antigravity"} {
				other := filepath.Join(home, ".gemini", dir, "mcp_config.json")
				if st, err := os.Lstat(other); err == nil && st.Mode().IsRegular() {
					return other, errors.New("Open Antigravity first so it can finish moving its settings.")
				}
			}
		}
	}
	for _, p := range candidates {
		raw, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return p, err
		}
		entries, err := scanner.Entries(agent, raw)
		if err != nil {
			return p, errors.New("MCPScope cannot check this profile. Check its format and try again.")
		}
		if _, ok := entries[name]; ok {
			return p, fmt.Errorf("This profile already defines %s. Keep this agent on project settings or move its entry first.", name)
		}
	}
	return "", nil
}

func readPersonalRecord(path, name string) (personalRecord, []byte, error) {
	var rec personalRecord
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &rec) != nil || rec.Server != name || len(rec.Entries) == 0 {
		return rec, nil, fmt.Errorf("cannot verify which personal entries belong to %s. Restore the backup from when it became Global", name)
	}
	return rec, raw, nil
}

// Each active owner of a shared file carries its original creation and
// permission information. This lets the last one restore the file correctly
// without relying on the order in which the switches are turned off.
func (g *globalChange) otherOwners() (map[string]personalEntry, error) {
	out := map[string]personalEntry{}
	for _, name := range sortedKeys(g.before.Global.Servers) {
		if name == g.Server || !g.before.Global.Servers[name].Enabled {
			continue
		}
		rec, _, err := readPersonalRecord(personalRecordPath(g.StateDir, name), name)
		if err != nil {
			return nil, err
		}
		for _, e := range rec.Entries {
			out[e.Target] = e
		}
	}
	return out, nil
}

func (g *globalChange) buildPersonal() error {
	name := g.Server
	old := g.before.Global.Servers[name]
	g.personal.Server = name
	seen := map[string]string{}
	if old.Enabled {
		rec, raw, err := readPersonalRecord(g.recordPath, name)
		if err != nil {
			return err
		}
		g.personal = rec
		g.fingerprint("record", digest(raw))
		for _, e := range rec.Entries {
			if e.Sum == "" || !slices.Contains(old.Agents, e.Agent) || !filepath.IsAbs(e.Path) || !filepath.IsAbs(e.Target) || seen[e.Target] != "" {
				return errors.New("invalid Global file record")
			}
			seen[e.Target] = e.Agent
		}
	}
	if g.Enabled {
		for _, agent := range g.report.Agents {
			paths := renderer.PersonalFiles(agent)
			if len(paths) == 0 {
				return fmt.Errorf("cannot locate the settings of %s", agent)
			}
			for _, path := range paths {
				target, err := renderer.ResolveTarget(path)
				if err != nil {
					return err
				}
				if seen[target] == agent {
					continue
				}
				if seen[target] != "" {
					return fmt.Errorf("two agents use the same settings file %s", renderer.Tilde(path))
				}
				g.noChange = false
				seen[target] = agent
				g.personal.Entries = append(g.personal.Entries, personalEntry{Agent: agent, Path: path, Target: target})
			}
		}
	}
	owners, err := g.otherOwners()
	if err != nil {
		return err
	}
	for i := range g.personal.Entries {
		e := &g.personal.Entries[i]
		e.active = g.Enabled && slices.Contains(g.report.Agents, e.Agent)
		owner, shared := owners[e.Target]
		e.shared = shared
		if _, err := e.guard(); err != nil {
			g.block(e.Agent, e.Path, err.Error(), false)
			continue
		}
		if e.active {
			if p, err := shadowingSettings(e.Agent, e.Path, name); err != nil {
				if p == "" {
					p = e.Path
				}
				g.block(e.Agent, p, err.Error(), false)
				continue
			}
		}
		st, raw, err := describe(e.Target)
		if err != nil || st.EntryType != "file" && st.EntryType != "absent" {
			g.block(e.Agent, e.Path, "MCPScope cannot safely read this settings file.", false)
			continue
		}
		cfg, err := parseGlobal(e.Path, raw)
		if err != nil {
			g.block(e.Agent, e.Path, "Check the format of this settings file. MCPScope cannot edit it safely.", false)
			continue
		}
		ref := personalRef(e.Agent, name)
		found, has := cfg.byKey()[ref.key()]
		g.fingerprint(e.Agent, e.Path, e.Target, found.SHA256, fmt.Sprint(st.Mode))
		if cfg.twice(ref) {
			g.block(e.Agent, e.Path, "Several entries use this name. Give them distinct names first.", false)
			continue
		}
		if e.Agent == "opencode" && scanner.OpenCodeServer(name) && cfg.byKey()[(EntryRef{Object: []string{"mcp"}, Name: name}).key()].SHA256 != "" {
			g.block(e.Agent, e.Path, "An older OpenCode entry already uses this name.", false)
			continue
		}
		e.expected = found.SHA256
		if e.Sum != "" && has && found.SHA256 != e.Sum {
			g.block(e.Agent, e.Path, "This entry has been edited since it became Global. Move the edited entry aside before restoring the previous one.", false)
			continue
		}
		action := "remove"
		switch {
		case e.active && e.Sum == "":
			action = "add"
			e.Created, e.Mode = raw == nil, st.Mode
			if shared {
				e.Created, e.Mode, e.Groups = owner.Created, owner.Mode, owner.Groups
			}
			if has {
				if !g.Replace {
					g.block(e.Agent, e.Path, "This agent already has an entry named "+name+". Replace it only if it is the same server and account.", true)
					continue
				}
				action, e.Previous = "replace", found.text
			}
		case e.active:
			action = "update"
			if !has {
				action = "add"
				g.noChange = false
			}
		case e.Previous != "":
			action = "restore"
		case !has:
			action = "unchanged"
		}
		// Exercise the same editor on the preview, including malformed or
		// ambiguous tables. The preview never creates a key or touches disk.
		if _, err := g.personalText(e, raw, false); err != nil {
			g.block(e.Agent, e.Path, err.Error(), false)
			continue
		}
		g.report.Files = append(g.report.Files, GlobalFile{Agent: e.Agent, Path: renderer.Tilde(e.Path), Action: action})
	}
	return nil
}

// personalText edits one entry in the latest text, retaining all unrelated
// settings, including per-folder Claude entries in this very same file.
func (g *globalChange) personalText(e *personalEntry, raw []byte, applying bool) ([]byte, error) {
	ref := personalRef(e.Agent, g.Server)
	cfg, err := parseGlobal(e.Path, raw)
	if err != nil {
		return nil, errors.New("MCPScope cannot read this settings file.")
	}
	found, has := cfg.byKey()[ref.key()]
	if cfg.twice(ref) {
		return nil, renderer.ErrFileChanged
	}
	if found.SHA256 != e.expected {
		return nil, renderer.ErrFileChanged
	}
	if has {
		if err := cfg.drop(ref); err != nil {
			return nil, err
		}
	}
	put := e.Previous
	if e.active {
		key := g.remoteKey
		if !applying {
			key = "preview"
		}
		put, err = renderer.PersonalEntry(g.after, g.Server, e.Agent, key, g.ManifestPath, renderer.Options{StateDir: g.StateDir})
		if err != nil {
			return nil, err
		}
	}
	if put != "" {
		if cfg.doc != nil {
			made, err := cfg.doc.Set(ref.Object, g.Server, json.RawMessage(put))
			if err != nil {
				return nil, err
			}
			if e.active && applying {
				e.Groups = max(e.Groups, made)
			}
		} else if err := cfg.put(globalEntry{ref, put}, nil); err != nil {
			return nil, err
		}
	} else if cfg.doc != nil {
		cfg.doc.DropEmpty(ref.Object, e.Groups)
	}
	if e.active {
		sum := cfg.byKey()[ref.key()].SHA256
		if applying {
			e.Sum = sum
		}
		if sum == "" {
			return nil, errors.New("could not verify the new entry")
		}
	} else if !has && put == "" {
		return raw, nil
	}
	text := cfg.bytes()
	if !e.active && !e.shared && e.Created && (len(bytes.TrimSpace(text)) == 0 || cfg.doc != nil && len(bytes.TrimSpace(text)) > 0 && cfg.empty(takenEntries{removed: []EntryRef{ref}})) {
		return nil, nil
	}
	return text, nil
}

func (g *globalChange) writePersonal(b *change) error {
	for i := range g.personal.Entries {
		e := &g.personal.Entries[i]
		mode := os.FileMode(0600)
		if !e.active && !e.shared && e.Mode != 0 {
			mode = os.FileMode(e.Mode)
		}
		err := renderer.Again(func() error {
			ready, err := e.guard()
			if err != nil {
				return err
			}
			return b.editFileOnce(e.Path, mode, ready, func(now []byte) ([]byte, error) {
				return g.personalText(e, now, true)
			})
		})
		if err != nil {
			return renderer.FileError(e.Path, err)
		}
	}
	return nil
}
