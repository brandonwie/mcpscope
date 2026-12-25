package renderer

import "testing"

// The note about a file can have more than one part, and its words are no names of servers.
func TestTheNoteAboutAKeptEntry(t *testing.T) {
	const why = ", because somebody changed them and MCPScope is no longer behind them"
	entry := Action{Vendor: "codex", Path: "/web-app/.codex/config.toml"}
	for detail, stays := range map[string]map[string]bool{
		"": {"sentry": false},
		"kept the entry sentry, because somebody changed it and MCPScope is no longer behind it": {"sentry": true, "it": false},
		"kept the entries figma, linear and sentry" + why:                                        {"figma": true, "linear": true, "sentry": true, "them": false, "line": false},
		"it loses the entry old, because MCPScope has no such server; kept the entries figma and sentry" + why: {
			"old": false, "figma": true, "sentry": true, "them": false},
	} {
		rep := &Report{Actions: []Action{{Vendor: "claude", Path: "/web-app/.mcp.json", Status: "refused_tracked"}, {Vendor: "codex", Path: entry.Path, Status: "updated", Detail: detail}}}
		for server, want := range stays {
			if _, got := rep.outcome(entry, server); got != want {
				t.Errorf("%q: %s stays: %v", detail, server, got)
			}
		}
	}
}
