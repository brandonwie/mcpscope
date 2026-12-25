// Package t3code reads what T3 Code, another program that starts agents, has set for their servers.
// It reads one file and never writes one. What it cannot read says nothing: nobody should hear of T3
// Code because of a file that MCPScope does not understand.
package t3code

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
)

// maxSize is far more than the settings of a person need.
const maxSize = 4 << 20

// Settings is what T3 Code has set for the servers of its chats. It is nil when there is nothing to
// say. It holds names, and no address, command or key.
type Settings struct {
	Skipped  []string          `json:"disabledAgentMcpServers"` // servers of the agents that T3 Code leaves out
	Servers  map[string]server `json:"mcpServers"`              // its own ones, for all projects
	Projects map[string]struct {
		Servers map[string]server `json:"mcpServers"`
	} `json:"projectSettingsOverrides"`
}

// server is one of T3 Code's own servers.
type server struct {
	off bool
	way string // "address" or "command". Empty in a project for a switch of the one of all projects
}

// UnmarshalJSON knows the form that T3 Code saves, and the one of other agents that T3 Code takes too
// when a person copied it into the file.
func (s *server) UnmarshalJSON(raw []byte) error {
	var entry struct {
		Enabled   *bool `json:"enabled"` // on when it is missing
		Transport *struct {
			Type string `json:"type"`
		} `json:"transport"`

		Command   *string `json:"command"`
		URL       *string `json:"url"`
		ServerURL *string `json:"serverUrl"`
		Disabled  bool    `json:"disabled"`
	}
	if err := json.Unmarshal(raw, &entry); err != nil {
		return err
	}
	switch t := entry.Transport; {
	case t != nil && t.Type == "stdio":
		s.way = "command"
	case t != nil:
		s.way = "address"
	case entry.Command != nil:
		s.way, s.off = "command", entry.Disabled
	case entry.URL != nil || entry.ServerURL != nil:
		s.way, s.off = "address", entry.Disabled
	}
	if entry.Enabled != nil {
		s.off = !*entry.Enabled
	}
	return nil
}

// Home returns the folder of T3 Code, by the rule of T3 Code itself, or "" when there is none here.
func Home() string {
	dir := strings.TrimSpace(os.Getenv("T3CODE_HOME"))
	if dir == "" {
		dir = "~/.t3"
	}
	dir, err := manifest.ExpandHome(dir)
	if err != nil {
		return ""
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return ""
	}
	return dir
}

// Read returns the settings of T3 Code, or nil without a file that it can read.
func Read() *Settings {
	home := Home()
	if home == "" {
		return nil
	}
	path := filepath.Join(home, "userdata", "settings.json")
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() > maxSize {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	raw = scanner.StripJSONC(bytes.TrimPrefix(raw, []byte("\ufeff"))) // T3 Code allows both
	var s Settings
	if json.Unmarshal(raw, &s) != nil {
		return nil // T3 Code does not use such a file either
	}
	for _, own := range s.Servers {
		if own.way == "" {
			return nil // nor one with a server that leads nowhere
		}
	}
	return &s
}

// Off reports whether Claude Code and Codex start in T3 Code without their own server of this name.
// T3 Code ignores its list for a name that it has a server of its own for, also when that one is off.
func (s *Settings) Off(name string) bool {
	if s == nil || !slices.Contains(s.Skipped, name) {
		return false
	}
	if _, own := s.Servers[name]; own {
		return false
	}
	for _, project := range s.Projects {
		if project.Servers[name].way != "" {
			return false
		}
	}
	return true
}

// Server says how agents in T3 Code reach a server that T3 Code gives them itself. Projects can have
// different ones with the same name, so both ways can be true.
type Server struct {
	Address, Command bool
	InProject        bool // only in at least one project. The file does not say in which folder
}

func (o *Server) add(s server) {
	if !s.off {
		o.Address = o.Address || s.way == "address"
		o.Command = o.Command || s.way == "command"
	}
}

// Own returns T3 Code's own server of this name. ok is false when it has none, or only ones that are off.
func (s *Settings) Own(name string) (own Server, ok bool) {
	if s == nil {
		return own, false
	}
	everywhere := s.Servers[name]
	own.add(everywhere)
	found := own != Server{}
	for _, project := range s.Projects {
		if its, listed := project.Servers[name]; listed {
			if its.way == "" {
				its.way = everywhere.way
			}
			own.add(its)
		}
	}
	if ok = own != (Server{}); ok {
		own.InProject = !found
	}
	return own, ok
}
