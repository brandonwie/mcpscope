package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

// refused is a request that MCPScope itself does not let through, or that an open server refused, see
// refusedCall.
type refused struct {
	why   string // the value of ActivityEvent.Blocked, or empty when none of them fits
	words failure.Words
	sent  bool // the server got the request before, and it can change something there
}

const tryAgain = "Try again"

func (r *refused) Error() string {
	if r.sent {
		return mayHaveWorked(r.words).String()
	}
	return r.words.String()
}

// mayHaveWorked is for a request that the server got before its answer was lost, and that can change something there.
func mayHaveWorked(words failure.Words) failure.Words {
	words.Cause += ". The request may have worked, so check before you repeat it"
	if strings.HasPrefix(words.Fix, tryAgain) {
		words.Fix = ""
	}
	return words
}

// inWords explains the error of a request to server id. blocked is the value for the activity when
// MCPScope itself refused the request.
func (d *Daemon) inWords(id string, err error) (words failure.Words, blocked string) {
	var r *refused
	if errors.As(err, &r) {
		return r.words, r.why
	}
	return d.describe(id).Explain(err.Error()), ""
}

// blocked says why MCPScope refuses the requests for key now. asked is the exposure through which
// the request came.
func (d *Daemon) blocked(key scope, srv manifest.ServerConfig, asked string) *refused {
	d.mu.RLock()
	g, paused := d.grants[key], d.kills[key.server]
	d.mu.RUnlock()
	server := d.describe(key.server)
	signedIn, _, _ := d.serverAuthState(key.server, srv)
	because := func(why string) *refused { return &refused{why: why, words: server.Blocked(why, key.repo)} }
	switch {
	case !g.enabled:
		return because(failure.Off)
	case paused:
		return because(failure.Paused)
	case g.exposure == "gateway" && asked != "gateway":
		// The entry of the server itself stays in the config files, so agents still ask it.
		return &refused{why: failure.Off, words: failure.Words{Cause: server.Name + " is live in " + key.repo + ", through the gateway",
			Fix: "Use the tool mcpscope_call_tool of the server " + manifest.GatewayServerName}}
	case g.exposure != "gateway" && asked == "gateway":
		return notLive(server.Name, key.repo)
	case !signedIn && srv.EffectiveAuthTier() != "vaulted_header":
		return because(failure.SignedOut)
	case !signedIn && d.missingKey(srv) == "": // the header without a value gets it from a variable
		return &refused{why: failure.KeyMissing, words: server.Explain(errNoVariable.Error())}
	case !signedIn:
		return because(failure.KeyMissing)
	case d.root.Err() != nil:
		return &refused{words: failure.Words{Cause: "The service stopped or restarted during the request", Fix: tryAgain}}
	}
	return &refused{words: failure.Words{Cause: "The key, the sign-in or the settings of " + server.Name + " changed during the request", Fix: tryAgain}}
}

func notLive(name, repo string) *refused {
	return &refused{words: failure.Words{Cause: name + " is not behind the gateway in " + repo, Fix: "Call its own tools instead"}}
}

// describe returns what the words for a person can name about server id. It leaves out the address,
// because agents read these words too, and an address can hold a key.
func (d *Daemon) describe(id string) failure.Server {
	d.mu.RLock()
	m := d.manifest
	d.mu.RUnlock()
	for name, srv := range m.Servers {
		// A server that agents reach without the service can have the same ID.
		if srv.EffectiveBrokerID(name) == id && (srv.UsesDaemonProxy() || srv.Transport == "stdio") {
			return failure.Server{Name: name, Header: cmp.Or(d.missingKey(srv), firstKey(srv, func(string) bool { return true })),
				Log: stdio.Messages(d.opts.StateDir, id)}
		}
	}
	return failure.Server{Name: id}
}

// missingKey names a header whose key nobody has saved yet, or nothing.
func (d *Daemon) missingKey(srv manifest.ServerConfig) string {
	return firstKey(srv, func(ref string) bool {
		_, saved := d.oauth.Store.GetHeader(ref, srv.URL)
		return !saved
	})
}

func firstKey(srv manifest.ServerConfig, fits func(ref string) bool) (header string) {
	for _, header := range slices.Sorted(maps.Keys(srv.Headers)) {
		if ref := srv.Headers[header]; strings.HasPrefix(ref, manifest.VaultedHeaderPrefix) && fits(ref) {
			return header
		}
	}
	return ""
}

// emptyLists are the lists of a server that has nothing.
var emptyLists = map[string]string{
	"tools/list":               `{"tools":[]}`,
	"resources/list":           `{"resources":[]}`,
	"resources/templates/list": `{"resourceTemplates":[]}`,
	"prompts/list":             `{"prompts":[]}`,
}

// refuse answers a request without the server. A list is then empty and not an error: after an
// error, an agent can take the server for signed out and stop asking for good.
func (d *Daemon) refuse(w http.ResponseWriter, req rpcRequest, ev ActivityEvent, r *refused, started time.Time) {
	text := "MCPScope: " + r.Error()
	w.Header().Set("X-MCPScope-Cache", ev.CacheStatus)
	switch empty, list := emptyLists[req.Method]; {
	case list:
		writeRPCResult(w, req.ID, []byte(empty))
	case req.Method == "tools/call":
		writeRPCResult(w, req.ID, toolError(text))
	default:
		writeRPCError(w, req.ID, -32001, text)
	}
	ev.Error, ev.Reason, ev.Blocked = text, r.words.Cause, r.why
	d.recordRPC(ev, started)
}

// toolError is the result of a tool that failed. The model of the agent reads it.
func toolError(text string) json.RawMessage {
	result, _ := json.Marshal(map[string]any{
		"isError": true,
		"content": []map[string]string{{"type": "text", "text": text}},
	})
	return result
}

// recordRPC records a request that got an answer, also when the answer is an error.
func (d *Daemon) recordRPC(ev ActivityEvent, started time.Time) {
	ev.StatusCode = http.StatusOK
	ev.LatencyMS = time.Since(started).Milliseconds()
	d.recordActivity(ev)
}
