package status

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

func remote(name, signIn string) Server {
	return Server{ServerInfo: ServerInfo{Name: name, Transport: "http", AuthTier: "broker", OAuthStatus: signIn}, Connected: true}
}

// refused is a server that shows its tools to everybody and refused a call of an agent.
func refused(name string, offersSignIn bool) Server {
	s := remote(name, "none")
	s.ToolCount = 3
	s.RefusedCall = &failure.RefusedCall{Method: "tools/call", Tool: "private", HTTPStatus: 401, OffersSignIn: offersSignIn}
	return s
}

func repo(slug string, servers ...string) Repo {
	r := Repo{Slug: slug, AbsPath: "/code/" + slug, PathExists: true, Vendors: []string{"claude"}}
	for _, name := range servers {
		r.Servers = append(r.Servers, RepoServer{ServerInfo: ServerInfo{Name: name}, Enabled: true})
	}
	return r
}

// unwritten is a repo in which the service cannot write a file.
func unwritten(slug, repair string) Repo {
	r := repo(slug)
	r.unwritten = broker.Unwritten{Repo: slug, Folders: 1, Problem: "MCPScope may not change .mcp.json: it is a link", Repair: repair}
	return r
}

// withOldKey is a repo with an agent that has an old key. repair is for its config files when they have it too.
func withOldKey(r Repo, repair string) Repo {
	r.oldKey, r.repair = true, repair
	return r
}

func online(servers []Server, repos ...Repo) *Snapshot {
	return &Snapshot{BrokerReachable: true, DaemonVersion: "0.4.0", CLIVersion: "0.4.0", Catalog: servers, Repos: repos, installed: true}
}

func TestAttention(t *testing.T) {
	last := func(lastError string, connected bool, tools int) []Server {
		s := remote("linear", "authenticated")
		s.LastError, s.Connected, s.ToolCount = failure.Clean(lastError), connected, tools
		return []Server{s}
	}
	const givenUp = `Post "https://mcp.example.com": context canceled`
	paused := remote("sentry", "disabled")
	paused.Killed = true
	atWork := online([]Server{remote("linear", "authenticated")}, repo("web-app", "linear"))
	atWork.keys = oauth.Damage{Err: errors.New("no"), Why: "It is damaged", Way: "Move it away", Command: "mv vault vault-damaged"}
	wiki := func(offersSignIn bool, lastError string) *Snapshot {
		s := refused("deepwiki", offersSignIn)
		s.LastError = lastError
		return online([]Server{paused, s}, repo("web-app", "deepwiki", "sentry"))
	}
	figma := remote("figma", "header_missing")
	figma.toSave = []string{"X-Api-Key", "X-App-Key"}
	readOnly, off, moved := repo("docs-site", "linear"), repo("web-app", "linear"), repo("mobile-app", "linear")
	readOnly.TrackOnly, off.Servers[0].Enabled, moved.PathExists = true, false, false

	for name, tc := range map[string]struct {
		in   *Snapshot
		want []string // code, severity, server, repo, action, command; "/" separates
	}{
		"everything works": {
			online([]Server{remote("linear", "authenticated")}, repo("web-app", "linear")), nil,
		},
		"a server that needs no sign-in": {
			online([]Server{remote("deepwiki", "none")}, repo("web-app", "deepwiki")), nil,
		},
		"a call that such a server refused": {
			wiki(false, ""),
			[]string{
				"call_refused/info/deepwiki//set_header/mcpscope vault set-header deepwiki <header> --value-stdin",
				"server_paused/info/sentry//resume/mcpscope resume sentry",
			},
		},
		"a refused call where somebody can sign in": {
			wiki(true, ""),
			[]string{"call_refused/info/deepwiki//sign_in/mcpscope login deepwiki", "server_paused/info/sentry//resume/mcpscope resume sentry"},
		},
		"a problem counts more than a refused call": {
			wiki(true, "upstream deepwiki HTTP 502"),
			[]string{"server_error/warning/deepwiki///mcpscope verify web-app deepwiki", "server_paused/info/sentry//resume/mcpscope resume sentry"},
		},
		"no service hides what only the service knows": {
			&Snapshot{Catalog: []Server{remote("linear", "daemon_offline"), paused}, Repos: []Repo{repo("web-app", "linear", "sentry"), moved}},
			[]string{
				"service_offline/critical///start_service/mcpscope service install",
				"repo_missing/warning//mobile-app/remove_repo/mcpscope remove-repo mobile-app",
				"server_paused/info/sentry//resume/mcpscope resume sentry",
			},
		},
		"config files that the service cannot write": {
			online([]Server{paused}, unwritten("docs-site", "mcpscope adopt"), repo("web-app", "sentry"), unwritten("api-server", "")),
			[]string{
				"files_not_written/warning//api-server//mcpscope doctor",
				"files_not_written/warning//docs-site//mcpscope adopt",
				"server_paused/info/sentry//resume/mcpscope resume sentry",
			},
		},
		"settings that MCPScope cannot use": {
			&Snapshot{damaged: "The file is damaged", oldData: true}, []string{"settings_damaged/critical////mcpscope doctor"},
		},
		"a key store that nobody can open is why the service does not start": {
			&Snapshot{keys: atWork.keys}, []string{"key_store_damaged/critical////mv vault vault-damaged"},
		},
		"a service that runs works without its key store": {
			atWork, []string{"key_store_damaged/warning////mv vault vault-damaged"},
		},
		"settings of an older version replace the missing service": {
			&Snapshot{oldData: true, Catalog: []Server{paused}, Repos: []Repo{repo("web-app", "sentry")}},
			[]string{"old_data/critical///move_data/mcpscope migrate-home", "server_paused/info/sentry//resume/mcpscope resume sentry"},
		},
		"a computer that cannot start the service by itself": {
			&Snapshot{byHand: true}, []string{"service_offline/critical///start_service/mcpscope serve"},
		},
		"a service that hangs needs a restart": {
			&Snapshot{stuck: true, installed: true}, []string{"service_offline/critical///restart_service/mcpscope service restart"},
		},
		"no command restarts a service that is not installed": {
			&Snapshot{stuck: true}, []string{"service_offline/critical///restart_service/mcpscope service install"},
		},
		"without systemd, this command says how to restart it by hand": {
			&Snapshot{stuck: true, byHand: true}, []string{"service_offline/critical///restart_service/mcpscope service restart"},
		},
		"this process may not ask the service": {
			&Snapshot{blocked: true}, []string{"service_offline/warning////mcpscope status"},
		},
		"another build of the service": {
			&Snapshot{BrokerReachable: true, DaemonOutdated: true, DaemonVersion: "0.3.2", CLIVersion: "0.4.0", installed: true},
			[]string{"service_outdated/warning///restart_service/mcpscope service restart"},
		},
		"only existing repos that have the server on count": {
			online([]Server{remote("linear", "sign_in_required")}, readOnly, off, moved),
			[]string{"repo_missing/warning//mobile-app/remove_repo/mcpscope remove-repo mobile-app"},
		},
		"a server that nobody uses": {online([]Server{remote("linear", "sign_in_required")}), nil},
		"the most severe first, then by repo, then by server": {
			online([]Server{figma, remote("linear", "sign_in_required"), paused}, repo("api-server", "sentry", "linear"), moved, repo("web-app", "figma")),
			[]string{
				"header_missing/warning/figma//set_header/mcpscope vault set-header figma X-Api-Key --value-stdin",
				"sign_in_required/warning/linear//sign_in/mcpscope login linear",
				"repo_missing/warning//mobile-app/remove_repo/mcpscope remove-repo mobile-app",
				"server_paused/info/sentry//resume/mcpscope resume sentry",
			},
		},
		"a server that the service does not know": {
			online([]Server{remote("linear", "unregistered")}, repo("web-app", "linear")),
			[]string{"server_error/warning/linear//restart_service/mcpscope service restart"},
		},
		"no connection": {
			online(last(`Post "https://mcp.example.com": dial tcp: no such host`, false, 0), repo("api-server", "linear"), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope verify api-server linear"},
		},
		"a failure after a good start": {
			online(last("upstream linear HTTP 502", true, 5), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope verify web-app linear"},
		},
		"a sign-in that the server refuses in another way": {
			online(last("oauth discovery failed for https://mcp.example.com: HTTP 403", false, 0), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope vault set-header linear <header> --value-stdin"},
		},
		"a server that refuses to start a session": {
			online(last("upstream RPC error -32000: not ready", false, 0), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope verify web-app linear"},
		},
		"a server that refuses to list its tools": {
			online(last("upstream RPC error -32603: not in this plan", true, 0), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope verify web-app linear"},
		},
		"a server that has no tools": {
			online(last("upstream RPC error -32601: Method not found", true, 0), repo("web-app", "linear")), nil,
		},
		"one request that a working server refused": {
			online(last("upstream RPC error -32602: unknown tool", true, 5), repo("web-app", "linear")), nil,
		},
		"a refusal in the words of the service": {
			online(last("upstream RPC error -32602: upstream linear rejected vaulted header (HTTP 401)", true, 5), repo("web-app", "linear")), nil,
		},
		"agents with an old key": {
			online(nil, withOldKey(repo("web-app"), ""), withOldKey(repo("api-server"), "mcpscope render --repo api-server")),
			[]string{"old_local_key/warning//api-server//mcpscope render --repo api-server", "old_local_key/warning//web-app//"},
		},
		"an old key where something else comes first": {
			online(nil, withOldKey(moved, "mcpscope render"), withOldKey(unwritten("web-app", ""), "mcpscope render")),
			[]string{"repo_missing/warning//mobile-app/remove_repo/mcpscope remove-repo mobile-app", "files_not_written/warning//web-app//mcpscope doctor"},
		},
		"an agent that gave up on one request": {
			online(last(givenUp, true, 5), repo("web-app", "linear")), nil,
		},
		"an agent that gave up on a server that does not answer": {
			online(last(givenUp, false, 0), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope verify web-app linear"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := attention(tc.in)
			if got == nil {
				t.Error("the list is null in JSON, want []")
			}
			var have []string
			for _, a := range got {
				have = append(have, strings.Join([]string{a.Code, a.Severity, a.Server, a.Repo, a.Action, a.Command}, "/"))
				if text := a.Title + a.Detail; a.Title == "" || a.Detail == "" || strings.ContainsAny(text, "{}") {
					t.Errorf("incomplete text in %+v", a)
				}
			}
			if !slices.Equal(have, tc.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(have, "\n  "), strings.Join(tc.want, "\n  "))
			}
		})
	}
}

// Two builds can have the same number.
func TestWordsForAnotherBuild(t *testing.T) {
	for service, want := range map[string]string{
		"0.3.2": "It runs 0.3.2, not 0.4.0, so some features may not work until it restarts.",
		"0.4.0": "It runs another build of 0.4.0, so some features may not work until it restarts.",
	} {
		got := attention(&Snapshot{BrokerReachable: true, DaemonOutdated: true, DaemonVersion: service, CLIVersion: "0.4.0"})
		if len(got) != 1 || got[0].Detail != want {
			t.Errorf("got %+v, want %q", got, want)
		}
	}
}

// Nobody can close an agent in T3 Code. A new chat has the new key there.
func TestWordsForAnOldKey(t *testing.T) {
	for repair, want := range map[string]string{
		"":                "It gets no servers. Close and start it again.",
		"mcpscope render": "It gets no servers. Write its config files again, then close and start it.",
	} {
		s := online(nil, withOldKey(repo("web-app"), repair))
		if got := attention(s); len(got) != 1 || got[0].Detail != want {
			t.Errorf("got %+v, want %q", got, want)
		}
		s.hasT3 = true
		want += " In T3 Code, start a new chat."
		if got := attention(s); len(got) != 1 || got[0].Detail != want {
			t.Errorf("with T3 Code: got %+v, want %q", got, want)
		}
	}
}

func TestOneItemPerProblem(t *testing.T) {
	signedOut := remote("linear", "sign_in_required")
	signedOut.LastError, signedOut.Connected = "upstream linear HTTP 500", false
	repos := []Repo{repo("api-server", "linear"), repo("docs-site", "linear"), repo("web-app", "linear")}

	got := attention(online([]Server{signedOut}, repos...))
	if len(got) != 1 || got[0].Detail != "Agents in api-server, docs-site and web-app cannot use it until you sign in." {
		t.Fatalf("want one item that names the three repos, got %+v", got)
	}

	signedOut.Killed = true
	if got = attention(online([]Server{signedOut}, repos...)); len(got) != 1 || got[0].Code != "server_paused" {
		t.Fatalf("a paused server must not also ask for a sign-in: %+v", got)
	}
}

// The agents of api-server start this local server themselves. Those of web-app reach it
// through the service, so only they notice what is wrong with it there.
func localServer(mode string, paused bool) *Snapshot {
	server := remote("postgres-local", "")
	server.Transport, server.StdioMode, server.Killed, server.LastError = "stdio", mode, paused, "upstream RPC error -32000: no database"
	api, web := repo("api-server", "postgres-local"), repo("web-app", "postgres-local")
	api.Servers[0].ServerInfo, web.Servers[0].ServerInfo = server.ServerInfo, server.ServerInfo
	api.Servers[0].Exposure, web.Servers[0].Exposure = "native", "gateway"
	s := online([]Server{server}, api, web)
	s.Attention = attention(s)
	return s
}

func TestAttentionForALocalServer(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		paused  bool
		command string
		agents  string
	}{
		{"shim", false, "mcpscope verify web-app postgres-local", "agents in web-app may not"},
		{"daemon_managed", false, "mcpscope verify api-server postgres-local", "agents in api-server and web-app may not"},
		{"shim", true, "mcpscope resume postgres-local", "Agents in api-server and web-app cannot"}, // api-server starts it through MCPScope
		{"direct", true, "mcpscope resume postgres-local", "Agents in web-app cannot"},
	} {
		got := localServer(tc.mode, tc.paused).Attention
		if len(got) != 1 || got[0].Command != tc.command || !strings.Contains(got[0].Detail, tc.agents) {
			t.Errorf("%s, paused %v: want %q and %q, got %+v", tc.mode, tc.paused, tc.command, tc.agents, got)
		}
	}
}

func TestGlobalAttentionWithoutProjects(t *testing.T) {
	server := remote("notes", "sign_in_required")
	server.Global = true
	items := attention(online([]Server{server}))
	if len(items) != 1 || items[0].Server != "notes" || !strings.Contains(items[0].Command, "login") {
		t.Fatalf("missing global sign-in: %+v", items)
	}
}
