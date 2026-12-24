package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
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
}

// switchResult is what `toggle --json` prints.
type switchResult struct {
	Repo     string           `json:"repo"`
	Server   string           `json:"server"`
	Enabled  bool             `json:"enabled"`
	Applies  string           `json:"applies_to,omitempty"` // "live" or "new_sessions"
	Exposure string           `json:"exposure"`
	Render   *renderer.Report `json:"render"`

	readOnly string // the folder, when the repository is connected read only
	offline  bool
}

func setupToggle(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	approveStdio := fs.Bool("approve-stdio", false, "allow the service to run the command of this local server")
	exposure := fs.String("exposure", "", "how agents get the server: `native|gateway`")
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
		enabled, err := parseSwitch(word)
		if err != nil {
			return err
		}
		return serverSwitch{
			manifestPath: *path, repo: args[0], server: args[1], enabled: enabled,
			exposure: *exposure, approveStdio: *approveStdio, noRender: *noRender,
		}.run(*asJSON)
	}
}

func setupSwitch(enabled bool) func(*flag.FlagSet) action {
	return func(fs *flag.FlagSet) action {
		path := manifestFlag(fs)
		repo := repoFlag(fs, "change this")
		asJSON := jsonFlag(fs)
		return func(args []string) error {
			m, err := loadServer(*path, args[0])
			if err != nil {
				return err
			}
			slug, err := findRepo(m, *repo)
			if err != nil {
				return err
			}
			return serverSwitch{manifestPath: *path, repo: slug, server: args[0], enabled: enabled}.run(*asJSON)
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
	if s.enabled && !res.offline && res.readOnly == "" {
		blocked = blocker(s.manifestPath, s.server)
	}
	res.print(term.New(os.Stdout), blocked)
	return nil
}

// blocker says what still keeps agents from a server that is on, and how to change that.
func blocker(path, name string) (words string) {
	_ = callService(path, 3*time.Second, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		list, err := bc.ListServers(ctx)
		for _, st := range list {
			if st.ID != m.Servers[name].EffectiveBrokerID(name) {
				continue
			}
			switch state := st.EffectiveOAuthStatus(); {
			case !st.Enabled:
				words = "It is paused everywhere. Allow it again with: mcpscope resume " + name
			case state == "sign_in_required":
				words = "Agents cannot use it until you sign in: mcpscope login " + name
			case state == "header_missing":
				words = "Agents cannot use it until you store its key: mcpscope vault set-header " + name + " <header> --value-stdin"
			}
		}
		return err
	})
	return words
}

func (r *switchResult) print(p *term.Printer, blocked string) {
	state := p.Green("on")
	if !r.Enabled {
		state = p.Yellow("off")
	}
	p.Printf("Turned %s %s in %s. ", r.Server, state, r.Repo)
	switch {
	case blocked != "":
		p.Printf("%s\n", blocked)
	case r.readOnly != "":
		p.Printf("It is connected read only, so agents do not see this. To change that: mcpscope adopt %s\n", shellPath(r.readOnly))
	case r.Applies == "live":
		p.Printf("Running agents see it now.\n")
	case r.offline:
		p.Printf("It applies when the service runs again. Start it with: %s\n", startCommand())
	default:
		p.Printf("It applies to new agent sessions.\n")
	}
}

// apply saves the switch and tells the running service. The result is not nil after an
// error when the renderer refused, so that the caller can show why.
func (s serverSwitch) apply() (*switchResult, error) {
	res := &switchResult{Repo: s.repo, Server: s.server, Enabled: s.enabled}
	var (
		m         *manifest.Manifest
		wasNative bool
		rewrite   bool // the config files change, and only a new session reads them
	)
	err := manifest.WithLock(s.manifestPath, func() (err error) {
		if m, err = loadManifest(s.manifestPath); err != nil {
			return err
		}
		repo, ok := m.Repos[s.repo]
		if !ok {
			return unknownRepo(m, s.repo)
		}
		previous, had := repo.Servers[s.server]
		wasNative = had && previous.EffectiveExposure() == "native"
		if len(repo.Vendors) == 0 {
			res.readOnly = repo.Path
		}
		if err := s.change(m); err != nil {
			return err
		}
		res.Exposure = m.Repos[s.repo].Servers[s.server].EffectiveExposure()
		if !s.noRender {
			// Look first, so that a refusal leaves the manifest as it was.
			pre, err := renderer.Render(m, renderer.Options{RepoFilter: s.repo, DryRun: true})
			if err != nil {
				return err
			}
			if pre.Refused {
				res.Render = pre
				return errors.New("Git tracks a config file of this repository, or another tool wrote it, so MCPScope changed nothing. See: mcpscope audit")
			}
			for _, a := range pre.Actions {
				rewrite = rewrite || a.Status == "would_update"
			}
		}
		if err := manifest.Save(s.manifestPath, m); err != nil {
			return err
		}
		if rewrite {
			res.Render, err = renderer.Render(m, renderer.Options{RepoFilter: s.repo, EnsureExclude: true})
		}
		return err
	})
	if err != nil {
		if res.Render != nil && res.Render.Refused {
			return res, err
		}
		return nil, err
	}
	srv := m.Servers[s.server]
	nativeLive := !rewrite && (!s.noRender || wasNative) && srv.EffectiveStdioMode() != "direct"
	res.Applies = "new_sessions"
	if err := s.tell(m, res.Exposure); err == nil && (res.Exposure == "gateway" || nativeLive) {
		res.Applies = "live"
	} else {
		res.offline = err != nil && notRunning(err)
	}
	return res, nil
}

func (s serverSwitch) change(m *manifest.Manifest) error {
	repo := m.Repos[s.repo]
	srv, ok := m.Servers[s.server]
	if !ok {
		return unknownServer(m, s.server)
	}
	toggle := repo.Servers[s.server]
	toggle.Enabled = s.enabled
	switch s.exposure {
	case "":
	case "native":
		toggle.Exposure = s.exposure
	case "gateway":
		if srv.Transport == "stdio" && !srv.AllowDaemonStdio {
			if !s.approveStdio {
				return fmt.Errorf("the service would run the command of %s. Allow that with --approve-stdio", s.server)
			}
			srv.AllowDaemonStdio = true
			m.Servers[s.server] = srv
		}
		if !throughService(srv) || !repo.GatewayEnabled() {
			return errors.New("only a server that goes through MCPScope works through the gateway, in a repository whose gateway is on")
		}
		for _, agent := range repo.Vendors {
			if !srv.AllowsVendor(agent) {
				return fmt.Errorf("%s is closed for %s, and the gateway serves every agent of the repository", s.server, agentName(agent))
			}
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

// tell applies the switch in the running service. That call also reads the manifest again.
func (s serverSwitch) tell(m *manifest.Manifest, exposure string) error {
	srv := m.Servers[s.server]
	if throughService(srv) {
		bc, err := broker.NewClient(m.Broker)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err = bc.SetRepoServerState(ctx, s.repo, srv.EffectiveBrokerID(s.server), s.enabled, exposure); err == nil || notRunning(err) {
			return err
		}
	}
	tellService(s.manifestPath, manifest.DefaultStateDir())
	return errors.New("the service does not serve this server")
}
