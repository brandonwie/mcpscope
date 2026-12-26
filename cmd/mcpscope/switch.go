package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/audit"
	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/gitrepo"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/renderer"
	"github.com/brandonwie/mcpscope/internal/term"
)

// serverSwitch turns one server on or off in one repository.
type serverSwitch struct {
	manifestPath, repo, server string
	enabled                    bool
	exposure                   string // "" keeps the current one
	approveStdio, noRender     bool
	useless                    bool // allow a switch that no agent sees: `toggle` did that in version 0.3
	remove                     bool // with off: take the server off the list too
	inherit                    bool // use the computer default, resolved under the manifest lock
}

// switchResult is what `toggle --json` prints.
type switchResult struct {
	Repo     string           `json:"repo"`
	Server   string           `json:"server"`
	Enabled  bool             `json:"enabled"`
	Applies  string           `json:"applies_to,omitempty"` // "live" or "new_sessions"
	Exposure string           `json:"exposure"`
	Render   *renderer.Report `json:"render"`
	Removed  bool             `json:"removed,omitempty"`  // the server is off the list, with `off --remove`
	Outdated string           `json:"outdated,omitempty"` // why a config file does not have the switch yet, although the settings do
	Problem  string           `json:"problem,omitempty"`  // why the service does not have the switch yet, and what to do

	agents   []string // that can use the server in this repository
	trust    string   // whether Codex uses its config files there, in the words of audit.CodexTrust.Of
	stopped  string   // why Codex does not start there, and what to do
	unlisted bool     // it was not on the list before
	inherit  bool     // the repository now follows the computer default
	unseen   error    // why no agent gets the server from MCPScope
	stale    error    // the config files that still say something else
}

func setupToggle(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	approveStdio := fs.Bool("approve-stdio", false, "with --exposure gateway: allow the service to run the command of this local server")
	exposure := fs.String("exposure", "", "how agents get the server: `native|gateway` (default: no change, or native for a server that is new there)")
	noRender := fs.Bool("no-render", false, "change only the manifest, and write no config files")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		word := strings.ToLower(args[2])
		switch word { // kill does not take these two, because "kill notion enable" reads both ways
		case "enable":
			word = "on"
		case "disable":
			word = "off"
		}
		inherit := word == "inherit"
		var enabled bool
		if inherit {
			if *exposure != "" || *approveStdio {
				return usagef("inherit uses the computer default without --exposure or --approve-stdio")
			}
		} else {
			var err error
			if enabled, err = parseSwitch(word); err != nil {
				return err
			}
		}
		return serverSwitch{
			manifestPath: *path, repo: args[0], server: args[1], enabled: enabled,
			exposure: *exposure, approveStdio: *approveStdio, noRender: *noRender, useless: true, inherit: inherit,
		}.run(*asJSON)
	}
}

func setupSwitch(enabled bool) func(*flag.FlagSet) action {
	return func(fs *flag.FlagSet) action {
		path := manifestFlag(fs)
		repo := repoFlag(fs, "change this")
		remove := new(bool)
		if !enabled {
			remove = fs.Bool("remove", false, "also take the server off the list of the repository")
		}
		asJSON := jsonFlag(fs)
		return func(args []string) error {
			return serverSwitch{manifestPath: *path, repo: *repo, server: args[0], enabled: enabled, remove: *remove}.run(*asJSON)
		}
	}
}

func parseSwitch(word string) (bool, error) {
	switch strings.ToLower(word) {
	case "on", "true", "1":
		return true, nil
	case "off", "false", "0":
		return false, nil
	}
	return false, usagef("expected on or off, not %q", word)
}

func (s serverSwitch) run(asJSON bool) error {
	res, err := s.apply()
	if asJSON && res != nil {
		if e := printJSON(res); err == nil {
			err = e
		}
	}
	if err != nil || asJSON {
		return err
	}
	blocked := ""
	if res.Enabled && res.unseen == nil && res.Problem == "" {
		blocked = blocker(s.manifestPath, s.server, res.Exposure)
	}
	res.print(term.New(os.Stdout), blocked)
	if res.Render != nil {
		sayNotes(res.Render.News())
	}
	if m, err := loadManifest(s.manifestPath); err == nil && m.Repos[res.Repo].Path != "" {
		sayUnfinished(manifest.DefaultStateDir(), s.manifestPath, foldersOf(m, res.Repo)...)
	}
	if res.stale != nil {
		fmt.Fprintln(os.Stderr, cleanLines(res.stale.Error()))
	}
	return nil
}

// isOn reports whether agents get a server from MCPScope anywhere. In a read-only repository they do not.
func isOn(m *manifest.Manifest, name string) bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(m.Repos)), func(r manifest.RepoConfig) bool {
		return r.Servers[name].Enabled && len(r.Vendors) > 0
	})
}

// unused says why no agent can use a server whose account is fine, and how to change that. It is empty
// when agents can. where is empty, or " on <host>" for another computer.
func unused(name, where string, paused, on bool) string {
	switch {
	case paused:
		return endPause(name, where)
	case !on:
		return "Turn it on in a repository" + where + " with: mcpscope on " + name
	}
	return ""
}

func endPause(name, where string) string {
	return "It is paused everywhere. Allow it again" + where + " with: mcpscope resume " + name
}

// blocker says what still keeps agents from a server that is on, and how to change that.
func blocker(path, name, exposure string) (words string) {
	paused := endPause(name, "")
	if m, err := loadManifest(path); err == nil {
		srv := m.Servers[name]
		if srv.EffectiveStdioMode() == "direct" {
			if exposure != "gateway" {
				return ""
			}
			paused = "It is paused for Live sessions. Allow it again with: mcpscope resume " + name
		}
		if pausedOnDisk(manifest.DefaultStateDir(), srv.EffectiveBrokerID(name)) {
			return paused
		}
	}
	_ = callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		st := answerOf(ctx, bc, m.Servers[name].EffectiveBrokerID(name))
		switch state := st.EffectiveOAuthStatus(); {
		case st.ID == "":
		case !st.Enabled:
			words = paused
		case state == "sign_in_required" && st.SignInUnknown:
			words = "It did not answer yet, so agents cannot use it. If it needs a sign-in: mcpscope login " + name
		case state == "sign_in_required":
			words = "Agents cannot use it until you sign in: mcpscope login " + name
		case state == "header_missing":
			words = "Agents cannot use it until you store its key: mcpscope vault set-header " + name + " <header> --value-stdin"
		}
		return nil
	})
	return words
}

func (r *switchResult) print(p *term.Printer, blocked string) {
	state := p.Green("on")
	if !r.Enabled {
		state = p.Yellow("off")
	}
	switch {
	case r.inherit:
		p.Printf("%s now follows the computer default in %s (%s). ", r.Server, r.Repo, state)
	case r.unlisted:
		p.Printf("%s is not on the list of %s, so nothing changed.\n", r.Server, r.Repo)
		return
	case r.Removed:
		p.Printf("Took %s %s the list of %s. ", r.Server, state, r.Repo)
	default:
		p.Printf("Turned %s %s in %s. ", r.Server, state, r.Repo)
	}
	switch {
	case r.unseen != nil:
		p.Printf("No agent sees that: %s\n", r.unseen)
	case blocked != "":
		p.Printf("%s\n", blocked)
	case r.Applies == "live":
		p.Printf("%s\n", r.noticed())
	case r.Problem != "":
		p.Printf("Agents do not see it yet, because %s\n", r.Problem)
	default:
		p.Printf("It applies to new agent sessions.\n")
	}
	if r.Enabled && r.unseen == nil && slices.Contains(r.agents, "codex") {
		sayTrust(r.Repo, r.trust)
	}
	if r.stopped != "" {
		p.Printf("%s\n", r.stopped)
	}
}

// noticed says when the agents notice a switch that works at once. Codex asks for the tools of a server
// only at the start of a chat. After a server goes off, Claude Code and Codex still list its tools in a
// running chat, but MCPScope refuses every call.
func (r *switchResult) noticed() string {
	switch {
	case !r.Enabled:
		return "Its tools stop working at once, also in running chats."
	case r.Exposure == "gateway":
		return "Agents reach it through the gateway at once, also in running chats."
	}
	var words []string
	if soon := except(r.agents, []string{"codex"}); len(soon) > 0 {
		words = append(words, fmt.Sprintf("%s %s it with the next message.", agentsInWords(soon), oneOrMany(soon, "has", "have")))
	}
	if slices.Contains(r.agents, "codex") && noTrust[r.trust] == "" && r.stopped == "" {
		words = append(words, "Codex has it in the next chat."+inT3Code("it"))
	}
	return strings.Join(words, " ")
}

// apply saves the switch and tells the running service. The result is not nil after an
// error when the renderer refused, so that the caller can show why, and when only a config file
// does not have the switch.
func (s serverSwitch) apply() (*switchResult, error) {
	res := &switchResult{Repo: s.repo, Server: s.server, Enabled: s.enabled}
	var (
		m         *manifest.Manifest
		wasNative bool
		rewrite   bool             // the config files change
		waits     bool             // only a new session reads what changes
		looked    *renderer.Report // at all files, before the settings changed
		late      error            // the settings changed, and a config file did not
	)
	err := manifest.WithLock(s.manifestPath, func() (err error) {
		if m, err = loadServer(s.manifestPath, s.server); err != nil {
			return err
		}
		if !s.useless { // on and off also take a path. Its worktree can have changed hands while we waited.
			if s.repo, err = findRepo(m, s.repo); err != nil {
				return err
			}
			res.Repo = s.repo
		}
		repo, ok := m.Repos[s.repo]
		if !ok {
			return unknownRepo(m, s.repo)
		}
		srv := m.Servers[s.server]
		if s.inherit {
			s.enabled = srv.DefaultFor(repo)
			if s.enabled {
				if err := noAgents(m, s.repo); err != nil {
					return err
				}
			}
			s.remove = !s.enabled
			res.Enabled, res.inherit = s.enabled, true
		} else if s.remove && srv.DefaultFor(repo) {
			return fmt.Errorf("%s is on by default. Keep it off in this repository with: mcpscope off %s --repo %s", s.server, s.server, s.repo)
		}
		res.agents = slices.DeleteFunc(slices.Clone(repo.Vendors), func(agent string) bool { return !m.Servers[s.server].AllowsVendor(agent) })
		res.trust = audit.LoadCodexTrust().Of(repo)
		// The list itself can change everywhere but in a repository that is connected read only.
		tolerant := s.useless || s.remove && len(repo.Vendors) > 0
		if res.unseen = notServed(m, s.repo, s.server); res.unseen != nil && !tolerant {
			return res.unseen
		}
		previous, had := repo.Servers[s.server]
		if res.unlisted = s.remove && !had; res.unlisted {
			res.Exposure = previous.EffectiveExposure()
			if !s.noRender && len(repo.Vendors) > 0 {
				if stale := renderer.StaleRemovedAgents(m, s.repo, s.server, renderer.Options{}); len(stale) > 0 {
					looked, _ = renderer.RenderAgents(m, s.repo, stale, renderer.Options{CheckOnly: true})
					res.unlisted = false
					res.Removed = true
					if res.Render, err = renderer.RenderAgents(m, s.repo, stale, renderer.Options{EnsureExclude: true}); err != nil {
						late = outdated(err)
					} else if looked != nil && refusedSince(looked, res.Render) {
						late = fmt.Errorf("the settings changed, but %w", res.Render.RefusedError())
					}
				}
			}
			return nil
		}
		wasNative = had && previous.EffectiveExposure() == "native"
		old, err := loadManifest(s.manifestPath) // change works on the maps of m
		if err != nil {
			return err
		}
		if err := s.change(m); err != nil {
			return err
		}
		res.Exposure = m.Repos[s.repo].Servers[s.server].EffectiveExposure()
		if s.remove {
			res.Exposure = previous.EffectiveExposure()
		}
		if res.Render, err = s.stopsCodex(old, m); err != nil {
			return err
		}
		if !s.noRender {
			// Look first, so that a refusal leaves the manifest as it was. Only a file that this
			// switch has to change can stop it.
			needed, err := renderer.RenderChange(old, m, s.repo, renderer.Options{DryRun: true})
			if err != nil {
				return err
			}
			// The service can always stop a server that goes through it.
			if needed.Refused && (s.enabled || startedByAgent(m.Servers[s.server])) {
				res.Render = needed
				return needed.RefusedError()
			}
			res.stale = needed.RefusedError()
			if looked, err = renderer.Render(m, renderer.Options{RepoFilter: s.repo, DryRun: true}); err != nil {
				return err
			}
			updates := func(rep *renderer.Report, codexToo bool) bool {
				return slices.ContainsFunc(rep.Actions, func(a renderer.Action) bool {
					return a.Status == "would_update" && (codexToo || a.Vendor != "codex")
				})
			}
			// An entry that stays, and that starts the server all the same, changes no file. The report has to name it.
			rewrite = updates(looked, true) || slices.ContainsFunc(looked.Actions, func(a renderer.Action) bool { return a.Starts })
			// The file of Codex can also change because of another server that its own settings turn off. And the
			// others have the server at once when only Codex needs its file for it.
			waits = updates(looked, false) || updates(needed, true) && !slices.ContainsFunc(res.agents, func(agent string) bool { return agent != "codex" })
		}
		if err := manifest.Save(s.manifestPath, m); err != nil {
			return err
		}
		res.Removed = s.remove
		if rewrite {
			if res.Render, err = renderer.Render(m, renderer.Options{RepoFilter: s.repo, EnsureExclude: true}); err != nil {
				late = outdated(err)
			} else if refusedSince(looked, res.Render) {
				late = fmt.Errorf("the settings changed, but %w", res.Render.RefusedError())
			}
		}
		return nil
	})
	if err != nil {
		if res.Render != nil && res.Render.Refused {
			return res, err
		}
		return nil, err
	}
	res.stopped = codexStopped(audit.LoadCodexTrust(), m, s.repo)
	if res.stopped == "" && s.enabled {
		res.stopped = codexRefused(m, s.repo, s.server)
	}
	if res.unlisted {
		res.Applies = "live" // it is off the list already
		return res, nil
	}
	srv := m.Servers[s.server]
	// Agents read their files only at the start, but they reach the server through MCPScope, so they
	// lose one at once that leaves their files.
	nativeLive := (!waits || s.remove) && (!s.noRender || wasNative) && srv.EffectiveStdioMode() != "direct"
	res.Applies = "new_sessions"
	served, err := s.tell(m, res.Exposure)
	// Without the service, what MCPScope puts in front of a local server reads the settings itself.
	served = served || notRunning(err) && !needsService(srv, res.Exposure)
	if served && res.unseen == nil && (res.Exposure == "gateway" || nativeLive) {
		res.Applies = "live"
	}
	if err != nil && (needsService(srv, res.Exposure) || !notRunning(err)) {
		res.Problem = serviceError(err).Error()
	}
	if res.stale != nil {
		res.stale = fmt.Errorf("The service blocks it, but %w", res.stale)
	}
	if late != nil {
		res.Outdated = late.Error()
	}
	return res, late
}

// stopsCodex refuses a switch after which Codex does not start in the repository, because its own
// settings reach the server in another way. Turning a server off can do that too: one that goes
// through the service comes into the config files all the same.
func (s serverSwitch) stopsCodex(old, m *manifest.Manifest) (*renderer.Report, error) {
	if s.noRender {
		return nil, nil
	}
	rep := &renderer.Report{Actions: renderer.CodexClashes(old, m, s.repo, renderer.Options{})}
	if rep.Refused = len(rep.Actions) > 0; !rep.Refused {
		return nil, nil
	}
	return rep, rep.RefusedError()
}

// refusedSince reports whether somebody changed a config file after the look at it, so that MCPScope
// could not write it any more. A file that was in the way before did not stop the switch either.
func refusedSince(looked, written *renderer.Report) bool {
	return slices.ContainsFunc(written.Actions, func(a renderer.Action) bool {
		return refused(a) && !slices.ContainsFunc(looked.Actions, func(b renderer.Action) bool { return b.Path == a.Path && refused(b) })
	})
}

// needsService reports whether agents reach a server only while the service runs. The other local
// servers read the switch from the manifest.
func needsService(srv manifest.ServerConfig, exposure string) bool {
	return exposure == "gateway" || srv.UsesDaemonProxy() || srv.UsesDaemonStdio()
}

// startedByAgent reports whether the agents start a local server themselves, without the service.
func startedByAgent(srv manifest.ServerConfig) bool {
	return srv.Transport == "stdio" && srv.EffectiveStdioMode() == "direct"
}

// notServed says why the agents of a repository do not get a server from MCPScope. It returns nil
// when they do, or would do as soon as it is on.
func notServed(m *manifest.Manifest, slug, server string) error {
	repo, srv := m.Repos[slug], m.Servers[server]
	if !throughService(srv) {
		return fmt.Errorf("each agent connects to %s by itself, so MCPScope has no part in it. Turn it on or off in the settings of the agents", server)
	}
	if len(repo.Vendors) > 0 && !slices.ContainsFunc(repo.Vendors, srv.AllowsVendor) {
		return fmt.Errorf("%s is only for %s, but %s uses %s", server, agentNamesOf(srv.Vendors), slug, agentNamesOf(repo.Vendors))
	}
	return noAgents(m, slug)
}

// noAgents says why no agent gets anything from MCPScope in a repository, or returns nil.
func noAgents(m *manifest.Manifest, slug string) error {
	repo := m.Repos[slug]
	dir, err := repoFolder(repo.Path)
	if err != nil {
		return fmt.Errorf("the folder of %s is gone: %s. If it moved, connect the new place with mcpscope adopt <folder>. To forget it: mcpscope remove-repo %s", slug, tilde(repo.Path), slug)
	}
	if len(repo.Vendors) > 0 {
		return nil
	}
	change := "To change that: mcpscope adopt " + shellPath(repo.Path)
	if _, err := locate(dir); errors.Is(err, gitrepo.ErrNotGit) {
		change = "It writes config files only in a repository with a work tree, and " + tilde(dir) + " is none"
	}
	return fmt.Errorf("%s is connected read only, so its agents get nothing from MCPScope. %s", slug, change)
}

func (s serverSwitch) change(m *manifest.Manifest) error {
	repo, srv := m.Repos[s.repo], m.Servers[s.server]
	if s.remove {
		delete(repo.Servers, s.server)
		return nil
	}
	toggle := repo.Servers[s.server]
	toggle.Enabled, toggle.Inherited = s.enabled, s.inherit
	if s.inherit {
		toggle.Exposure = "" // computer defaults use native exposure
	}
	switch s.exposure {
	case "":
	case "native":
		toggle.Exposure = s.exposure
	case "gateway":
		if !throughService(srv) || !repo.GatewayEnabled() {
			return errors.New("only a server that goes through MCPScope works through the gateway, in a repository whose gateway is on")
		}
		for _, agent := range repo.Vendors {
			if !srv.AllowsVendor(agent) {
				return fmt.Errorf("%s is closed for %s, and the gateway serves every agent of the repository", s.server, agentName(agent))
			}
		}
		// Last, so that nobody allows a command for a switch that cannot work.
		if srv.Transport == "stdio" && !srv.AllowDaemonStdio {
			if !s.approveStdio {
				return fmt.Errorf("the service would run the command of %s. Allow that with --approve-stdio", s.server)
			}
			srv.AllowDaemonStdio = true
			m.Servers[s.server] = srv
		}
		toggle.Exposure = s.exposure
	default:
		return usagef("--exposure is native or gateway, not %q", s.exposure)
	}
	if repo.Servers == nil {
		repo.Servers = map[string]manifest.ServerToggle{}
	}
	repo.Servers[s.server] = toggle
	m.Repos[s.repo] = repo
	return nil
}

func throughService(srv manifest.ServerConfig) bool {
	return srv.UsesDaemonProxy() || srv.Transport == "stdio"
}

// switchTimeout is how long a switch waits for the service. It is a variable for the test.
var switchTimeout = 3 * time.Second

// tell applies the switch in the running service. That call also reads the manifest again. An
// error means that the service is out of reach.
func (s serverSwitch) tell(m *manifest.Manifest, exposure string) (served bool, err error) {
	if !throughService(m.Servers[s.server]) {
		tellService(s.manifestPath, manifest.DefaultStateDir())
		return false, nil
	}
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), switchTimeout)
	defer cancel()
	if s.repo == "" { // a computer default can change several repositories at once
		err = bc.Reload(ctx)
		return err == nil, err
	}
	if s.remove { // there is nothing left to switch
		err = bc.Reload(ctx)
	} else {
		err = bc.SetRepoServerState(ctx, s.repo, m.Servers[s.server].EffectiveBrokerID(s.server), s.enabled, exposure)
	}
	if reason, _ := outage(err); err == nil || reason != "" {
		return err == nil, err
	}
	return false, reloadService(m.Broker, manifest.DefaultStateDir(), switchTimeout) // it does not know this server yet
}
