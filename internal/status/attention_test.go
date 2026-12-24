package status

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func remote(name, signIn string) Server {
	return Server{ServerInfo: ServerInfo{Name: name, Transport: "http", AuthTier: "broker", OAuthStatus: signIn}, Connected: true}
}

func repo(slug string, servers ...string) Repo {
	r := Repo{Slug: slug, AbsPath: "/code/" + slug, PathExists: true, Vendors: []string{"claude"}}
	for _, name := range servers {
		r.Servers = append(r.Servers, RepoServer{ServerInfo: ServerInfo{Name: name}, Enabled: true})
	}
	return r
}

func online(servers []Server, repos ...Repo) *Snapshot {
	return &Snapshot{BrokerReachable: true, DaemonVersion: "0.4.0", CLIVersion: "0.4.0", Catalog: servers, Repos: repos}
}

func TestAttention(t *testing.T) {
	failing := func(lastError string, connected bool) []Server {
		s := remote("linear", "authenticated")
		s.LastError, s.Connected = lastError, connected
		return []Server{s}
	}
	paused := remote("sentry", "disabled")
	paused.Killed = true
	figma := remote("figma", "header_missing")
	figma.vaulted = []string{"X-Figma-Token"}
	readOnly, off, moved := repo("docs-site", "linear"), repo("web-app", "linear"), repo("mobile-app", "linear")
	readOnly.TrackOnly, off.Servers[0].Enabled, moved.PathExists = true, false, false

	for name, tc := range map[string]struct {
		in   *Snapshot
		want []string // code, severity, server, repo, action, command; "/" separates
	}{
		"everything works": {
			online([]Server{remote("linear", "authenticated")}, repo("web-app", "linear")), nil,
		},
		"no service hides what only the service knows": {
			&Snapshot{Catalog: []Server{remote("linear", "daemon_offline"), paused}, Repos: []Repo{repo("web-app", "linear", "sentry"), moved}},
			[]string{
				"service_offline/critical///start_service/mcpscope service install",
				"repo_missing/warning//mobile-app/remove_repo/mcpscope remove-repo mobile-app",
				"server_paused/info/sentry//resume/mcpscope resume sentry",
			},
		},
		"a service that hangs needs a restart": {
			&Snapshot{stuck: true}, []string{"service_offline/critical///restart_service/mcpscope service restart"},
		},
		"another build of the service": {
			&Snapshot{BrokerReachable: true, DaemonOutdated: true, DaemonVersion: "0.3.2", CLIVersion: "0.4.0"},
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
				"header_missing/warning/figma//set_header/mcpscope vault set-header figma X-Figma-Token --value-stdin",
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
			online(failing(`Post "https://mcp.example.com": dial tcp: no such host`, false), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope verify web-app linear"},
		},
		"a failure after a good start": {
			online(failing("upstream linear HTTP 502", true), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope verify web-app linear"},
		},
		"a server that refuses to start a session": {
			online(failing("upstream RPC error -32000: not ready", false), repo("web-app", "linear")),
			[]string{"server_error/warning/linear///mcpscope verify web-app linear"},
		},
		"one request that a working server refused": {
			online(failing("upstream RPC error -32602: unknown tool", true), repo("web-app", "linear")), nil,
		},
		"an agent that hung up": {
			online(failing(`Post "https://mcp.example.com": context canceled`, false), repo("web-app", "linear")), nil,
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

func TestReason(t *testing.T) {
	long := strings.Repeat("x", 300)
	for in, want := range map[string]string{
		"upstream linear HTTP 502":                                  "It answered with HTTP 502",
		`Post "https://mcp.example.com": context deadline exceeded`: "It did not respond",
		"tls: bad\n certificate":                                    `It failed with "tls: bad certificate"`,
		long:                                                        fmt.Sprintf(`It failed with "%s..."`, long[:97]),
	} {
		if got := reason(in); got != want {
			t.Errorf("reason(%.60q) = %q, want %q", in, got, want)
		}
	}
}
