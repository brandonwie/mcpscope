package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/status"
	"github.com/brandonwie/mcpscope/internal/term"
)

func setupKill(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		paused, err := parseSwitch(args[1])
		if err != nil {
			return err
		}
		return setPaused(*path, args[0], paused, *asJSON)
	}
}

func setupPause(paused bool) func(*flag.FlagSet) action {
	return func(fs *flag.FlagSet) action {
		path := manifestFlag(fs)
		asJSON := jsonFlag(fs)
		return func(args []string) error {
			if _, err := loadServer(*path, args[0]); err != nil {
				return err
			}
			return setPaused(*path, args[0], paused, *asJSON)
		}
	}
}

// setPaused stops or allows a server in every repository at once. The service remembers it
// outside of the manifest, so that no config file changes.
func setPaused(path, name string, paused, asJSON bool) error {
	return callService(path, 10*time.Second, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		id, err := serviceID(m, name) // kill also takes the ID that the service uses
		if err != nil {
			return err
		}
		if srv, ok := m.Servers[name]; !ok {
			name = catalogName(m, id)
		} else if err := checkPause(m, name, srv, paused); err != nil {
			return err
		}
		change := bc.EnableServer
		if paused {
			change = bc.DisableServer
		}
		if err := change(ctx, id); err != nil {
			return err
		}
		direct := status.DirectRepos(m, name)
		if asJSON {
			answer := map[string]any{"server": id, "killed": paused, "transport": bc.Transport}
			if paused && len(direct) > 0 {
				answer["direct_repos"], answer["notice"] = direct, status.DirectNotice(direct)
			}
			return printJSON(answer)
		}
		p := term.New(os.Stdout)
		if paused && m.Servers[name].EffectiveStdioMode() == "direct" {
			p.Printf("%s %s for Live sessions. ", p.Yellow("Paused"), name)
			if note := status.DirectNotice(direct); note != "" {
				p.Printf("%s ", note)
			}
			p.Printf("Resume with: mcpscope resume %s\n", name)
		} else if paused {
			p.Printf("%s %s everywhere. Agents get no tools from it until: mcpscope resume %s\n", p.Yellow("Paused"), name, name)
		} else {
			p.Printf("%s %s. The repositories that have it on can use it again.\n", p.Green("Resumed"), name)
		}
		return nil
	})
}

// pausedOnDisk reports whether a server was paused when the service saved that the last time. The
// program in front of a local server keeps to it while no service runs.
func pausedOnDisk(stateDir, id string) bool {
	raw, err := os.ReadFile(filepath.Join(stateDir, "state", "kills.json"))
	var paused map[string]bool
	return err == nil && json.Unmarshal(raw, &paused) == nil && paused[id]
}

// checkPause refuses a server that MCPScope does not stand in front of.
func checkPause(m *manifest.Manifest, name string, srv manifest.ServerConfig, paused bool) error {
	switch {
	case !throughService(srv):
		return fmt.Errorf("each agent connects to %s by itself, so MCPScope cannot pause it. Turn it off in the settings of the agents", name)
	case paused && !reachesService(m, name, srv):
		return fmt.Errorf("each agent starts %s by itself (stdio_mode=direct), so MCPScope cannot pause it. Set stdio_mode to shim in the manifest, or use the gateway", name)
	}
	return nil
}

// reachesService reports if MCPScope sits between the agents and this server anywhere.
func reachesService(m *manifest.Manifest, name string, srv manifest.ServerConfig) bool {
	if srv.EffectiveStdioMode() != "direct" {
		return true
	}
	for _, repo := range m.Repos {
		if t := repo.Servers[name]; t.Enabled && t.EffectiveExposure() == "gateway" && repo.GatewayEnabled() && slices.ContainsFunc(repo.Vendors, srv.AllowsVendor) {
			return true
		}
	}
	return false
}
