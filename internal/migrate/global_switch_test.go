package migrate

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

func globalHome(t *testing.T) *sandbox {
	s := newSandbox(t)
	for _, key := range []string{"OPENCODE_CONFIG_DIR", "XDG_CONFIG_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Setenv(key, "")
	}
	m := catalog("notion", "linear")
	m.SchemaVersion = 1
	m.Servers["clock"] = manifest.ServerConfig{Transport: "stdio", Command: "demo-clock", Args: []string{"--local"}, Env: map[string]string{"FORMAT": "long"}, StartupTimeout: 31}
	s.save(m)
	return s
}

func (s *sandbox) global(o GlobalOptions) *GlobalReport {
	s.Helper()
	o.DryRun = true
	rep, err := SwitchGlobal(o)
	s.must(err)
	if len(rep.Blocked) > 0 {
		s.Fatalf("preview blocked: %+v", rep.Blocked)
	}
	o.PlanSHA256 = rep.PlanSHA256
	o.DryRun = false
	rep, err = SwitchGlobal(o)
	s.must(err)
	return rep
}

func TestGlobalRoundTrip(t *testing.T) {
	for _, name := range []string{"notion", "clock"} {
		t.Run(name, func(t *testing.T) {
			s := globalHome(t)
			m := s.settings()
			var dirs []string
			for _, slug := range []string{"first", "second", "unlisted"} {
				d := s.newRepo(slug)
				dirs = append(dirs, d)
				if slug == "first" {
					dirs = append(dirs, s.worktree(d, "topic"))
				}
				repo := manifest.RepoConfig{Path: "$HOME/" + slug, Worktrees: "auto", Vendors: slices.Clone(renderer.Agents), Servers: map[string]manifest.ServerToggle{"linear": {Enabled: true}}}
				if slug != "unlisted" {
					repo.Servers[name] = manifest.ServerToggle{Enabled: slug == "first"}
				}
				m.Repos[slug] = repo
			}
			s.save(m)
			s.update()
			before := s.settings()
			paths := map[string]string{}
			vendors := map[string]string{}
			has := func(p, id string) bool {
				t.Helper()
				entries, err := scanner.Entries(vendors[p], []byte(s.read(p)))
				s.must(err)
				return entries[id] != nil
			}
			for _, d := range dirs {
				for _, a := range renderer.Agents {
					p := renderer.ConfigFile(d, a)
					paths[p] = s.read(p)
					vendors[p] = a
					if has(p, name) != (filepath.Base(d) != "unlisted") {
						t.Fatalf("bad fixture: %s", p)
					}
				}
			}
			initial := s.tree(s.home)
			plan, err := SwitchGlobal(GlobalOptions{Server: name, Enabled: true, DryRun: true})
			s.must(err)
			if len(plan.Blocked) > 0 || len(plan.Files) < 4 || len(plan.PlanSHA256) != 64 || !slices.Equal(plan.ProjectOn, []string{"first"}) || !slices.Equal(plan.ProjectOff, []string{"second"}) || !slices.Equal(plan.ProjectUnlisted, []string{"unlisted"}) {
				t.Fatalf("unexpected plan: %+v", plan)
			}
			s.same("preview", s.tree(s.home), initial)
			enabled := s.global(GlobalOptions{Server: name, Enabled: true})
			if enabled.BackupID == "" {
				t.Fatal("no backup")
			}
			active := s.settings()
			if active.SchemaVersion != 2 || !reflect.DeepEqual(before.Repos, active.Repos) || !active.Global.Servers[name].Enabled {
				t.Fatal("stored switches changed")
			}
			s.update()
			for p := range paths {
				if has(p, name) || !has(p, "linear") {
					t.Errorf("unexpected project entries in %s", p)
				}
			}
			for _, a := range renderer.Agents {
				for _, p := range renderer.PersonalFiles(a) {
					raw := s.read(p)
					entries, err := scanner.Entries(a, []byte(raw))
					s.must(err)
					if len(entries) != 1 || entries[name] == nil {
						t.Errorf("missing %s in %s", name, p)
					}
					ds := scanner.ExtractJSONServerMap(entries)
					if len(ds) != 1 || !ds[0].AlreadyBrokered {
						t.Errorf("would offer to import our own entry: %s", p)
					}
					if name == "clock" && (!strings.Contains(raw, "--global") || strings.Contains(raw, "--repo")) {
						t.Errorf("bad global shim: %s", p)
					}
					if name == "notion" && !strings.Contains(raw, "/mcp/g/notion") {
						t.Errorf("wrong route: %s", p)
					}
				}
			}
			later := s.worktree(dirs[0], "later")
			s.update()
			for _, a := range renderer.Agents {
				vendors[renderer.ConfigFile(later, a)] = a
			}
			if has(renderer.ConfigFile(later, "codex"), name) {
				t.Fatal("new worktree got a duplicate")
			}
			off := s.global(GlobalOptions{Server: name})
			if off.BackupID == "" || !reflect.DeepEqual(before.Repos, s.settings().Repos) || s.settings().Global.Servers[name].Enabled {
				t.Fatal("original choices were lost")
			}
			for p, want := range paths {
				if got := s.read(p); got != want {
					t.Errorf("file was not restored: %s", p)
				}
			}
			for _, a := range renderer.Agents {
				if !has(renderer.ConfigFile(later, a), name) {
					t.Errorf("missing restored server in new worktree for %s", a)
				}
				for _, p := range renderer.PersonalFiles(a) {
					if strings.Contains(s.read(p), name) {
						t.Errorf("global server left in %s", p)
					}
				}
			}
		})
	}
}

func TestGlobalReplaceAndUndo(t *testing.T) {
	s := globalHome(t)
	p := filepath.Join(s.home, ".claude.json")
	const own = `{"mcpServers":{"clock":{"command":"my-own-clock","args":["keep-this"]}},"unrelated":true}`
	s.write(p, own)
	o := GlobalOptions{Enabled: true, Server: "clock", Agents: []string{"claude"}, DryRun: true}
	plan, err := SwitchGlobal(o)
	s.must(err)
	if len(plan.Blocked) != 1 || !plan.Blocked[0].Replace {
		t.Fatalf("not protected: %+v", plan)
	}
	o.DryRun = false
	_, err = SwitchGlobal(o)
	if err == nil || s.read(p) != own {
		t.Fatal("overwrote private setting")
	}
	o.Replace, o.DryRun = true, true
	approved, err := SwitchGlobal(o)
	s.must(err)
	if approved.ReviewSHA256 == "" || approved.ReviewSHA256 != plan.ReviewSHA256 || approved.PlanSHA256 == plan.PlanSHA256 {
		t.Fatal("approval must bind to the reviewed inputs and produce a distinct plan")
	}
	s.write(p, strings.Replace(own, "my-own-clock", "another-clock", 1))
	updated, err := SwitchGlobal(o)
	s.must(err)
	if updated.ReviewSHA256 == plan.ReviewSHA256 {
		t.Fatal("changed entry at the same path still has consent")
	}
	s.write(p, own)
	result := s.global(o)
	shown, _ := json.Marshal(result)
	if strings.Contains(string(shown), "keep-this") || strings.Contains(s.read(p), "keep-this") {
		t.Fatal("private value in output")
	}
	s.write(p, strings.Replace(s.read(p), `"unrelated":true`, `"unrelated":false`, 1))
	undo := s.restore(result.BackupID)
	if !strings.Contains(s.read(p), "keep-this") || !strings.Contains(s.read(p), `"unrelated":false`) {
		t.Fatal("user changes lost")
	}
	s.restore(undo.UndoBackupID)
	if !s.settings().Global.Servers["clock"].Enabled || !strings.Contains(s.read(p), "--global") {
		t.Fatal("redo failed")
	}
}

func TestGlobalStopsOnDriftAndStalePlan(t *testing.T) {
	s := globalHome(t)
	p := filepath.Join(s.home, ".codex/config.toml")
	s.write(p, "model = \"example\"\n")
	o := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"codex"}, DryRun: true}
	rep, err := SwitchGlobal(o)
	s.must(err)
	o.DryRun, o.PlanSHA256 = false, rep.PlanSHA256
	s.write(p, s.read(p)+"[mcp_servers.clock]\ncommand = \"local-clock\"\n")
	if _, err := SwitchGlobal(o); !errors.Is(err, ErrPlanChanged) {
		t.Fatalf("stale preview applied: %v", err)
	}
	s.write(p, "model = \"example\"\n")
	s.global(o)
	edited := strings.Replace(s.read(p), "demo-clock", "different-clock", 1)
	s.write(p, edited)
	if _, err := SwitchGlobal(GlobalOptions{Server: "clock"}); err == nil || s.read(p) != edited || !s.settings().Global.Servers["clock"].Enabled {
		t.Fatal("overwrote edited entry")
	}
}

func TestGlobalRollsBackEveryFile(t *testing.T) {
	s := globalHome(t)
	s.connect(s.newRepo("app"), with("clock"))
	p := filepath.Join(s.home, ".claude.json")
	s.write(p, `{"keep":true}`)
	before := s.read(s.path)
	stub := renderer.ConfigFile(filepath.Join(s.home, "app"), "claude")
	original := s.read(stub)
	fail := errors.New("injected abort")
	old := atStep
	t.Cleanup(func() { atStep = old })
	atStep = func(n int) error {
		if n == 3 {
			atStep = old
			return fail
		}
		return nil
	}
	_, err := SwitchGlobal(GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude", "codex"}})
	if !errors.Is(err, fail) || s.read(s.path) != before || s.read(p) != `{"keep":true}` || original != s.read(stub) {
		t.Fatalf("rollback failed: %v", err)
	}
	if _, err := os.Stat(personalRecordPath(s.state, "clock")); !os.IsNotExist(err) {
		t.Fatal("left a receipt")
	}
}

func TestGlobalRefusesTrackedPersonalTarget(t *testing.T) {
	s := globalHome(t)
	repo := s.newRepo("dotfiles")
	p := filepath.Join(repo, "config.toml")
	s.write(p, "model = \"keep\"\n")
	s.git(repo, "add", "config.toml")
	link := filepath.Join(s.home, ".codex/config.toml")
	s.must(os.MkdirAll(filepath.Dir(link), 0700))
	s.must(os.Symlink(p, link))
	o := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"codex"}, Replace: true, DryRun: true}
	rep, err := SwitchGlobal(o)
	s.must(err)
	if len(rep.Blocked) != 1 || rep.Blocked[0].Replace {
		t.Fatal("a tracked target could be replaced")
	}
	o.DryRun = false
	if _, err := SwitchGlobal(o); err == nil || s.read(link) != "model = \"keep\"\n" {
		t.Fatal("changed a tracked target")
	}
}

func TestGlobalChangingAgentsAndRestoringToolChoices(t *testing.T) {
	s := globalHome(t)
	dir := s.newRepo("notes")
	wt := s.worktree(dir, "preview")
	m := s.settings()
	m.Repos["notes"] = manifest.RepoConfig{Path: "$HOME/notes", Worktrees: "auto", Vendors: []string{"claude", "codex"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true}, "linear": {Enabled: false}}}
	s.save(m)
	s.update()
	choices := map[string]string{}
	for _, d := range []string{dir, wt} {
		file := renderer.ConfigFile(d, "codex")
		answer := "\n[mcp_servers.notion.tools." + filepath.Base(d) + "]\napproval_mode = \"approve\"\n"
		s.write(file, s.read(file)+answer)
		choices[file] = answer
	}
	cli := filepath.Join(s.home, ".claude.json")
	codex := filepath.Join(s.home, ".codex", "config.toml")
	on := GlobalOptions{Server: "notion", Enabled: true, Agents: []string{"codex"}}
	s.global(on)
	for file := range choices {
		if strings.Contains(s.read(file), "notion") || strings.Contains(s.read(codex), "approval_mode") {
			t.Fatal("project choices escaped their worktree")
		}
	}
	if noop := s.global(on); noop.BackupID != "" {
		t.Fatal("an unchanged request made a backup")
	}
	on.Agents = []string{"claude", "codex"}
	s.global(on)
	if !strings.Contains(s.read(cli), "/mcp/g/notion") || !strings.Contains(s.read(codex), "/mcp/g/notion") {
		t.Fatal("missing personal entry after adding an agent")
	}
	on.Agents = []string{"claude"}
	change := s.global(on)
	for file, answer := range choices {
		if strings.Count(s.read(file), "approval_mode") != 1 || !strings.Contains(s.read(file), strings.TrimSpace(answer)) {
			t.Errorf("did not restore the tool choice for %s", file)
		}
	}
	if strings.Contains(s.read(codex), "notion") || !strings.Contains(s.read(cli), "/mcp/g/notion") {
		t.Fatal("wrong agent retained Global")
	}
	// The user withdraws one decision while Codex uses project files
	// again. Undo must use today's decisions for the next round trip.
	revoked := renderer.ConfigFile(dir, "codex")
	s.write(revoked, strings.ReplaceAll(s.read(revoked), strings.TrimSpace(choices[revoked]), ""))
	s.restore(change.BackupID)
	if !strings.Contains(s.read(codex), "/mcp/g/notion") {
		t.Fatal("undo did not restore the selected agents")
	}
	s.global(GlobalOptions{Server: "notion"})
	for file, answer := range choices {
		if file == revoked {
			if strings.Contains(s.read(file), "approval_mode") {
				t.Fatal("restored a revoked tool choice")
			}
			continue
		}
		if !strings.Contains(s.read(file), strings.TrimSpace(answer)) {
			t.Errorf("missing answer on full restore: %s", file)
		}
	}
	if !reflect.DeepEqual(m.Repos, s.settings().Repos) {
		t.Fatal("changed saved project choices")
	}
}

func TestGlobalSharedFileLastOwnerAndBackups(t *testing.T) {
	s := globalHome(t)
	agents := slices.Clone(renderer.Agents)
	for _, id := range []string{"notion", "linear"} {
		s.global(GlobalOptions{Server: id, Enabled: true, Agents: agents})
	}
	s.global(GlobalOptions{Server: "notion"})
	for _, agent := range agents {
		for _, p := range renderer.PersonalFiles(agent) {
			fi, err := os.Stat(p)
			s.must(err)
			if fi.Mode().Perm() != 0600 || !strings.Contains(s.read(p), "linear") {
				t.Fatalf("wrong remaining settings in %s", p)
			}
		}
	}
	off := s.global(GlobalOptions{Server: "linear"})
	for _, agent := range agents {
		for _, p := range renderer.PersonalFiles(agent) {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Errorf("empty Global file left in %s", p)
			}
		}
	}
	rec := s.backup(off.BackupID)
	if only := rec.onlyCopies(s.state); len(only) != 0 {
		t.Fatalf("unnecessary backup retention: %v", only)
	}
	undo := s.restore(off.BackupID)
	if s.backup(off.BackupID).RestoredAt == "" || s.backup(undo.UndoBackupID).Kind != "restore" {
		t.Fatal("undo did not finish as a restore")
	}
	if _, err := DeleteBackups(s.state, []string{off.BackupID}); err != nil {
		t.Fatal(err)
	}
}

func TestGlobalPartialGatewayRejectedEvenAfterChangingRepo(t *testing.T) {
	s := globalHome(t)
	m := s.settings()
	m.Repos["notes"] = manifest.RepoConfig{Path: "$HOME/notes", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"notion": {Enabled: true, Exposure: "gateway"}}}
	next, err := m.WithGlobal("notion", true, []string{"claude"})
	s.must(err)
	repo := next.Repos["notes"]
	repo.Vendors = append(repo.Vendors, "codex")
	next.Repos["notes"] = repo
	if err := next.Validate(); err == nil || !strings.Contains(err.Error(), "share its live connection") {
		t.Fatalf("partial live server allowed: %v", err)
	}
}

func TestGlobalProtectsAliasesAndClaudeProfiles(t *testing.T) {
	s := globalHome(t)
	dir := s.newRepo("demo")
	m := s.settings()
	m.Servers["clock-copy"] = m.Servers["clock"]
	m.Repos["demo"] = manifest.RepoConfig{Path: "$HOME/demo", Vendors: []string{"claude"}, Servers: map[string]manifest.ServerToggle{"clock-copy": {Enabled: true}, "linear": {Enabled: true}}}
	s.save(m)
	s.update()
	project := renderer.ConfigFile(dir, "claude")
	initial := s.read(project)
	o := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude"}, DryRun: true}
	checkBlock := func(where string) {
		t.Helper()
		preview, err := SwitchGlobal(o)
		s.must(err)
		if len(preview.Blocked) == 0 || preview.Blocked[0].Replace {
			t.Fatalf("expected a protected entry in %s: %+v", where, preview)
		}
	}
	s.write(project, strings.Replace(initial, "demo-clock", "other-command", 1))
	checkBlock("project")
	s.write(project, initial)
	profile := filepath.Join(s.home, "profile")
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	alternate := filepath.Join(profile, ".claude.json")
	config, _ := json.Marshal(map[string]any{"projects": map[string]any{dir: map[string]any{"mcpServers": map[string]any{"clock-copy": map[string]any{"command": "other-command"}}}}})
	s.write(alternate, string(config))
	checkBlock("secondary profile")
	s.must(os.Remove(alternate))
	s.global(o)
	if strings.Contains(s.read(project), "clock-copy") || !strings.Contains(s.read(alternate), "--global") {
		t.Fatal("alias remained in project or did not reach the profile")
	}
	s.global(GlobalOptions{Server: "clock"})
	if s.read(project) != initial {
		t.Fatal("edited alias or changed the order of the original entries")
	}
}

func TestGlobalKeepsUnrelatedEditsOnSameFile(t *testing.T) {
	s := globalHome(t)
	file := filepath.Join(s.home, ".claude.json")
	s.write(file, "{\"mcpServers\":{\"clock\":{\"command\":\"original\",\"args\":[]}},\"theme\":\"light\"}")
	o := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude"}, Replace: true, DryRun: true}
	rep, err := SwitchGlobal(o)
	s.must(err)
	s.write(file, "{\"theme\":\"dark\",\"mcpServers\":{\"clock\":{\"args\": [], \"command\":\"original\"}}}")
	o.PlanSHA256, o.DryRun = rep.PlanSHA256, false
	_, err = SwitchGlobal(o)
	s.must(err)
	if !strings.Contains(s.read(file), "dark") {
		t.Fatal("unrelated settings were overwritten")
	}
	s.global(GlobalOptions{Server: "clock"})
	if text := s.read(file); !strings.Contains(text, "dark") || !strings.Contains(text, "original") {
		t.Fatal("lost original entry or unrelated edit")
	}
}

func TestGlobalUndoRefusesChangedServer(t *testing.T) {
	s := globalHome(t)
	file := filepath.Join(s.home, ".claude.json")
	s.write(file, `{"mcpServers":{"clock":{"command":"original"}}}`)
	s.global(GlobalOptions{Server: "clock", Enabled: true, Replace: true, Agents: []string{"claude"}})
	off := s.global(GlobalOptions{Server: "clock"})
	m := s.settings()
	srv := m.Servers["clock"]
	srv.Env = map[string]string{"FORMAT": "new"}
	m.Servers["clock"] = srv
	s.save(m)
	before := s.read(file)
	_, err := Restore(s.state, off.BackupID)
	if err == nil || !strings.Contains(err.Error(), "changed again") || s.read(file) != before || s.settings().Global.Servers["clock"].Enabled {
		t.Fatalf("restored an old approval on a changed server: %v", err)
	}
}

func TestGlobalAfterRestoringAnImport(t *testing.T) {
	for _, active := range []bool{true, false} {
		t.Run(map[bool]string{true: "active", false: "disabled"}[active], func(t *testing.T) {
			s := globalHome(t)
			claude := filepath.Join(s.home, ".claude.json")
			s.write(claude, `{"mcpServers":{"sentry":{"type":"http","url":"https://mcp.sentry.dev/mcp"}}}`)
			id := s.importSentry(claude)
			s.global(GlobalOptions{Server: "sentry", Enabled: true, Agents: []string{"codex"}})
			if !active {
				s.global(GlobalOptions{Server: "sentry"})
			}
			rep := s.restore(id)
			now := s.settings()
			_, has := now.Servers["sentry"]
			row, listed := now.Global.Servers["sentry"]
			if has != active || listed != active || row.Enabled != active {
				t.Fatalf("inconsistent catalog after Undo: %v", rep.Skipped)
			}
			if active && !strings.Contains(strings.Join(rep.Skipped, " "), "Global") {
				t.Fatal("missing explanation for kept server")
			}
		})
	}
}

func TestGlobalAfterInterruptedWrite(t *testing.T) {
	s := globalHome(t)
	profile := filepath.Join(s.home, "other-profile")
	t.Setenv("OPENCODE_CONFIG_DIR", profile)
	before := s.read(s.path)
	id, bundle := s.cutOff(func() { s.global(GlobalOptions{Server: "notion", Enabled: true, Agents: []string{"opencode"}}) })
	journal := filepath.Join(bundle, notesFile)
	// An open note records the temporary file's directory before rename.
	s.write(journal, strings.TrimRight(s.read(journal), "\n"))
	temp := filepath.Join(profile, ".mcpscope-76543.tmp")
	s.write(temp, "temporary")
	if len(openNote(journal)) == 0 || !slices.Contains(stoppedIn(s.state), profile) {
		t.Fatal("fixture has no open write")
	}
	rep := s.restore(id)
	if rep.UndoBackupID != "" || s.read(s.path) != before || s.backup(id).RestoredAt == "" {
		t.Fatal("incomplete recovery")
	}
	for _, path := range []string{temp, journal, personalRecordPath(s.state, "notion"), filepath.Join(profile, "opencode.json")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("left %s after recovery", path)
		}
	}
}

func TestGlobalAddAndRemoveAgentWithPersonalSettings(t *testing.T) {
	s := globalHome(t)
	claude := filepath.Join(s.home, ".claude.json")
	codex := filepath.Join(s.home, ".codex", "config.toml")
	s.write(claude, `{"mcpServers":{"clock":{"command":"original-clock"}}}`)
	s.write(codex, "model = \"sample\"\n\n[mcp_servers.clock]\ncommand = \"original-clock\"\nstartup_timeout_sec = 60\ndisabled_tools = [\"set_time\"]\n")
	s.must(os.Chmod(codex, 0644))
	onlyClaude := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude"}, Replace: true}
	s.global(onlyClaude)
	both := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude", "codex"}, DryRun: true}
	plan, err := SwitchGlobal(both)
	s.must(err)
	if len(plan.Blocked) != 1 || plan.Blocked[0].Agent != "codex" || !plan.Blocked[0].Replace {
		t.Fatalf("wrong replacement warning: %+v", plan.Blocked)
	}
	both.Replace = true
	s.global(both)
	if strings.Contains(s.read(codex), "set_time") || !strings.Contains(s.read(codex), "--global") {
		t.Fatal("Codex was not updated")
	}
	onlyClaude.Replace = false
	change := s.global(onlyClaude)
	if !strings.Contains(s.read(codex), "set_time") || !strings.Contains(s.read(claude), "--global") {
		t.Fatal("failed to return Codex to its own settings")
	}
	s.restore(change.BackupID)
	if !strings.Contains(s.read(codex), "--global") {
		t.Fatal("undo did not restore Codex as a Global agent")
	}
	s.global(GlobalOptions{Server: "clock"})
	fi, err := os.Stat(codex)
	s.must(err)
	if fi.Mode().Perm() != 0644 || !strings.Contains(s.read(codex), "set_time") || !strings.Contains(s.read(claude), "original-clock") {
		t.Fatal("one agent lost original settings or permissions")
	}
}

func TestGlobalRepairsMissingPersonalEntryWithoutDroppingBackup(t *testing.T) {
	s := globalHome(t)
	file := filepath.Join(s.home, ".claude.json")
	s.write(file, `{"mcpServers":{"clock":{"command":"original"}}}`)
	o := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude"}, Replace: true}
	s.global(o)
	s.write(file, `{"theme":"dark"}`)
	o.Replace = false
	repair := s.global(o)
	if repair.BackupID == "" || !strings.Contains(s.read(file), "--global") {
		t.Fatal("did not repair missing personal entry")
	}
	s.global(GlobalOptions{Server: "clock"})
	if !strings.Contains(s.read(file), "original") || !strings.Contains(s.read(file), "dark") {
		t.Fatal("lost replaced entry or newer unrelated settings")
	}
}

func TestGlobalUnreviewableFilesStayUntouched(t *testing.T) {
	for _, c := range []struct {
		name, agent, file, contents string
	}{
		{"invalid personal JSON", "claude", ".claude.json", "{"},
		{"Codex profile with same name", "codex", ".codex/work.config.toml", "[mcp_servers.clock]\ncommand = \"mine\"\n"},
		{"damaged Codex profile", "codex", ".codex/damaged.config.toml", "[mcp_servers.clock\n"},
		{"OpenCode second config", "opencode", ".config/opencode/opencode.jsonc", `{"mcp":{"clock":{"type":"local","command":["my-clock"]}}}`},
		{"Antigravity before migration", "agy", ".gemini/antigravity/mcp_config.json", "{}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := globalHome(t)
			p := filepath.Join(s.home, c.file)
			s.write(p, c.contents)
			before := s.read(s.path)
			o := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{c.agent}, DryRun: true, Replace: true}
			plan, err := SwitchGlobal(o)
			s.must(err)
			if len(plan.Blocked) != 1 || plan.Blocked[0].Replace || plan.Blocked[0].Agent != c.agent || plan.Blocked[0].Path != "~/"+c.file {
				t.Fatalf("wrong file or an unsafe replacement was offered: %+v", plan.Blocked)
			}
			o.DryRun = false
			if _, err := SwitchGlobal(o); err == nil || s.read(s.path) != before || s.read(p) != c.contents {
				t.Fatalf("blocked personal setup changed: %v", err)
			}
		})
	}
}

func TestGlobalRequiresAnIntactFileRecord(t *testing.T) {
	s := globalHome(t)
	o := GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude"}}
	s.global(o)
	p, record := filepath.Join(s.home, ".claude.json"), personalRecordPath(s.state, "clock")
	before, original := s.read(p), s.read(record)
	again := s.global(o)
	if again.BackupID != "" || len(again.Files) != 1 || again.Files[0].Action != "unchanged" {
		t.Fatal("a repeated request should not rewrite an active server")
	}
	for _, content := range []string{"{}", strings.Replace(original, "sha256", "missing", 1)} {
		s.write(record, content)
		if _, err := SwitchGlobal(GlobalOptions{Server: "clock"}); err == nil || s.read(p) != before || !s.settings().Global.Servers["clock"].Enabled {
			t.Fatalf("restored without a valid file record: %v", err)
		}
	}
	s.write(record, original)
	s.global(GlobalOptions{Server: "clock"})
	s.write(record, original)
	if _, err := SwitchGlobal(o); err == nil || !strings.Contains(err.Error(), "outstanding file record") || s.settings().Global.Servers["clock"].Enabled {
		t.Fatalf("ignored an unfinished earlier move: %v", err)
	}
}

func TestGlobalUndoDoesNotReplaceANewerPersonalAccount(t *testing.T) {
	s := globalHome(t)
	file := filepath.Join(s.home, ".claude.json")
	s.write(file, `{"mcpServers":{"clock":{"command":"original"}}}`)
	s.global(GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude"}, Replace: true})
	off := s.global(GlobalOptions{Server: "clock"})
	other := strings.Replace(s.read(file), "original", "new-command", 1)
	s.write(file, other)
	if _, err := Restore(s.state, off.BackupID); err == nil || !strings.Contains(err.Error(), "changed since this backup") || s.read(file) != other || s.settings().Global.Servers["clock"].Enabled {
		t.Fatalf("undo replaced a newer personal choice: %v", err)
	}
}

func TestGlobalRejectsUndoThatChangesASavedProject(t *testing.T) {
	s := globalHome(t)
	dir := s.newRepo("demo")
	s.connect(dir, with("linear"))
	change := s.connect(dir, with("notion"))
	s.global(GlobalOptions{Server: "notion", Enabled: true, Agents: []string{"claude"}})
	before := s.read(s.path)
	if _, err := Restore(s.state, change.BackupID); err == nil || !strings.Contains(err.Error(), "Global") || s.read(s.path) != before {
		t.Fatalf("an old repository backup changed a saved choice while Global was on: %v", err)
	}
	s.global(GlobalOptions{Server: "notion"})
	if !s.settings().Repos["demo"].Servers["notion"].Enabled {
		t.Fatal("the project did not return to on")
	}
	s.restore(change.BackupID)
	if _, listed := s.settings().Repos["demo"].Servers["notion"]; listed {
		t.Fatal("the original backup was no longer usable after turning Global off")
	}
}

func TestGlobalRejectsUndoOfOldServerRemoval(t *testing.T) {
	s := globalHome(t)
	s.connect(s.newRepo("demo"), with("notion"))
	server := s.settings().Servers["notion"]
	removed := s.remove("notion")
	// This account returned through an import, without any project switches.
	m := s.settings()
	m.Servers["notion"] = server
	s.save(m)
	s.global(GlobalOptions{Server: "notion", Enabled: true, Agents: []string{"claude"}})
	before := s.read(s.path)
	if _, err := RestoreBackup(s.state, removed.BackupID); err == nil || !strings.Contains(err.Error(), "Global") || s.read(s.path) != before {
		t.Fatalf("an older removal restored a switch under Global: %v", err)
	}
	s.global(GlobalOptions{Server: "notion"})
	if _, listed := s.settings().Repos["demo"].Servers["notion"]; listed {
		t.Fatal("a server without a saved choice appeared in the project")
	}
	s.takeBack(removed.BackupID)
	if !s.settings().Repos["demo"].Servers["notion"].Enabled {
		t.Fatal("could not take back the original removal after turning Global off")
	}
}

func TestGlobalSavedAliasSurvivesRemovalAttempt(t *testing.T) {
	s := globalHome(t)
	m := s.settings()
	m.Servers["clock-copy"] = m.Servers["clock"]
	s.save(m)
	s.connect(s.newRepo("demo"), with("clock-copy"))
	s.global(GlobalOptions{Server: "clock", Enabled: true, Agents: []string{"claude"}})
	before := s.read(s.path)
	if _, err := RemoveServer(RemoveOptions{Server: "clock-copy"}); err == nil || !strings.Contains(err.Error(), "Global") || s.read(s.path) != before {
		t.Fatalf("could delete a project choice hidden by a Global alias: %v", err)
	}
	s.global(GlobalOptions{Server: "clock"})
	if !s.settings().Repos["demo"].Servers["clock-copy"].Enabled {
		t.Fatal("the saved project alias did not return")
	}
}
