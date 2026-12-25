package renderer

import (
	"maps"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// environment returns the variables that the entry of a local server sets for an agent. Only Claude Code
// puts a value in the place of ${NAME}. For any other agent API_KEY=${API_KEY} would hide the value that
// API_KEY has where the agent runs, so its entry leaves that out, and the server gets the variable from
// there. PATH=/opt/bin:${PATH} needs more than that, and only the program in front of a server does it.
func environment(v string, srv manifest.ServerConfig, env map[string]string) map[string]string {
	if v != "claude" {
		maps.DeleteFunc(env, func(name, text string) bool {
			itself := "${" + name + "}"
			return text == itself || srv.EffectiveStdioMode() == "shim" && strings.Contains(text, itself)
		})
	}
	return env
}
