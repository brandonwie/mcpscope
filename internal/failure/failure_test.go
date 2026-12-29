package failure

import (
	"regexp"
	"strings"
	"testing"
)

const fakeKey = "ghp_" + "0123456789abcdefghijABCDEFGHIJ012345"

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"upstream linear HTTP 502": "upstream linear HTTP 502",
		// The address of a server can hold a key that RedactText does not know.
		`Post "https://mcp.example.com/notion?token=FAKE": EOF`:               "EOF",
		`reading: parse "https://mcp.example.com/notion?key=\"FAKE": no data`: "reading: no data",
		"see https://mcp.example.com/help?token=FAKE for help":                "see https://mcp.example.com/help for help",
		"api_key=abcdefghijklmnop refused":                                    "api_key=[REDACTED] refused",
		"the key " + fakeKey + " has no access":                               "the key [REDACTED] has no access",
		"Authorization: Bearer [REDACTED], password=hunter2hunter2":           "Authorization: Bearer [REDACTED], password=[REDACTED]",
		// These would clear the screen, set the window title, hide text and turn it around.
		"bad\x1b[2J \x1b]0;owned\a\u009b8m\u202e\r\n answer":  "bad answer",
		"no end \x1b]0;owned":                                 "no end 0;owned",
		"the key \x1b[1;31m" + fakeKey + "\x1b[0m is refused": "the key [REDACTED] is refused",
		// Each connection has another port on this computer.
		"read tcp 192.0.2.7:52344->198.51.100.2:443: read: connection reset by peer":                             "read tcp 198.51.100.2:443: read: connection reset by peer",
		"lookup mcp.example.com on [2001:db8::1]:53: read udp [2001:db8::7]:5353->[2001:db8::1]:53: i/o timeout": "lookup mcp.example.com on [2001:db8::1]:53: read udp [2001:db8::1]:53: i/o timeout",
	} {
		got := Clean(in)
		if got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
		// The service cleans a text before it stores it, and the status does it again.
		if again := Clean(got); again != got {
			t.Errorf("a second Clean turns %q into %q", got, again)
		}
	}
}

func TestHide(t *testing.T) {
	for _, tc := range []struct {
		text string
		keys []string
		want string
	}{
		{"the key blue-lagoon is wrong", []string{"blue-lagoon"}, "the key [REDACTED] is wrong"},
		{"blue-lagoon and blue-lagoon", []string{"", "blue-lagoon"}, "[REDACTED] and [REDACTED]"},
		{"got Bearer blue-lagoon", []string{"blue-lagoon", "Bearer blue-lagoon"}, "got [REDACTED]"},
		{"no refresh_token=1%2F%2Fblue+lagoon", []string{"1//blue lagoon"}, "no refresh_token=[REDACTED]"},
		{`{"error":"1\/\/blue-lagoon is over"}`, []string{"1//blue-lagoon"}, `{"error":"[REDACTED] is over"}`},
		{"the version is wrong", []string{"is"}, "the version is wrong"}, // no key is that short
	} {
		if got := Hide(tc.text, tc.keys...); got != tc.want {
			t.Errorf("Hide(%q, %q) = %q, want %q", tc.text, tc.keys, got, tc.want)
		}
	}
}

// A server can answer with a whole web page. The cut must not leave a part of a key, which no
// pattern knows any more.
func TestCleanCutsLongTexts(t *testing.T) {
	const longest = 4 << 10
	for name, in := range map[string]string{
		"a key at the end":       strings.Repeat("x", longest-20) + " " + fakeKey + strings.Repeat(" y", 1000),
		"one long word":          strings.Repeat("x", 3*longest),
		"letters of three bytes": strings.Repeat("한", 2*longest),
	} {
		got := Clean(in)
		if len(got) > longest || strings.Contains(got, "ghp_") || strings.Contains(got, "\ufffd") || len(got) < longest/2 {
			t.Errorf("%s: got %d bytes that end with %q", name, len(got), got[max(0, len(got)-30):])
		}
	}
}

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{
		"":                               "",
		"https://mcp.example.com/notion": "https://mcp.example.com/notion",
		"https://mcp.example.com/notion?key=FAKE&read_only=true#FAKE": "https://mcp.example.com/notion?key=[REDACTED]&read_only=[REDACTED]",
		"https://mcp.example.com/notion?FAKE":                         "https://mcp.example.com/notion?[REDACTED]",
		"https://mcp.example.com/notion?":                             "https://mcp.example.com/notion",
	} {
		if got := Address(in); got != want {
			t.Errorf("Address(%q) = %q, want %q", in, got, want)
		}
	}
}

// A server writes the text after the code, so that text must not look like the service's own.
func TestSignInRefused(t *testing.T) {
	for raw, want := range map[string]bool{
		"oauth sign-in required":        true,
		"upstream rejected OAuth token": true,
		"upstream github HTTP 401":      true,
		"refresh token failed (oauth sign-in required): token endpoint HTTP 400": true,
		"refresh token failed (oauth sign-in required): token endpoint HTTP 503": false,
		"upstream github HTTP 502":                             false,
		"upstream RPC error -32000: upstream billing HTTP 401": false,
		"upstream RPC error -32000: oauth sign-in required":    false,
		"upstream sentry rejected vaulted header (HTTP 401)":   false,
	} {
		if got := SignInRefused(raw); got != want {
			t.Errorf("SignInRefused(%q) = %v", raw, got)
		}
	}
	if !KeyRefused("upstream sentry rejected vaulted header (HTTP 401)") || KeyRefused("upstream RPC error 1: upstream sentry rejected vaulted header") {
		t.Error("KeyRefused does not know the words of the service")
	}
}

// A connection that broke says nothing about the server, and a whole answer of the wrong kind does.
func TestNotMCP(t *testing.T) {
	for raw, want := range map[string]bool{
		"decode upstream JSON-RPC: invalid character '<' looking for beginning of value": true,
		"decode upstream JSON-RPC: EOF":                                 true,
		"unexpected upstream JSON-RPC ID":                               true,
		"missing upstream JSON-RPC result":                              true,
		"json: cannot unmarshal string into Go struct field .Tools":     true,
		"decode upstream JSON-RPC: unexpected EOF":                      false,
		"decode upstream JSON-RPC: context deadline exceeded":           false,
		"decode upstream JSON-RPC: http2: client connection lost":       false,
		"reading upstream SSE response 7: EOF":                          false,
		"EOF":                                                           false,
		"upstream linear HTTP 503":                                      false,
		"upstream RPC error -32000: missing upstream JSON-RPC result":   false,
		"dial tcp: lookup linear.example on 1.1.1.1:53: no such host":   false,
		"http2: server sent GOAWAY and closed the connection; NO_ERROR": false,
		"the answer is larger than 16 MB":                               false,
	} {
		if got := NotMCP(raw); got != want {
			t.Errorf("NotMCP(%q) = %v", raw, got)
		}
	}
}

func TestMatters(t *testing.T) {
	const refused, noList = "upstream RPC error -32000: not ready", "upstream RPC error -32601: Method not found"
	for _, tc := range []struct {
		raw       string
		connected bool
		tools     int
		want      bool
	}{
		{"", false, 0, false},
		{"EOF", true, 5, true},
		{"EOF", false, 5, true},
		{refused, true, 5, false},
		{"incomplete tool list: " + refused, true, 5, true},
		{refused, false, 5, true},
		{refused, true, 0, true},
		{noList, true, 0, false}, // it has no tools at all
		{"context canceled", true, 5, false},
	} {
		if got := Matters(tc.raw, tc.connected, tc.tools); got != tc.want {
			t.Errorf("Matters(%q, %v, %d) = %v", tc.raw, tc.connected, tc.tools, got)
		}
	}
}

func TestExplain(t *testing.T) {
	t.Setenv("HOME", "/home/person")
	const (
		address = "Check the address with: mcpscope status"
		signIn  = ". Sign in again with: mcpscope login linear"
		log     = ". Read its messages in ~/.mcpscope/logs/stdio-linear.log"

		keyStore = "MCPScope did not start this sign-in, because it could not save it: MCPScope may not write into its key store in ~/.mcpscope/vault. " +
			"Give your user the right to do that: chmod -R u+rwX ~/.mcpscope/vault/"
	)
	onLinux(t)
	for _, tc := range []struct{ what, raw, want string }{
		{"missing page", "incomplete tool list: upstream RPC error -32602: cursor expired", `linear stopped listing its tools with "cursor expired". Try again later`},
		{"name not found", `oauth discovery failed for https://linear.example/mcp: Get "https://linear.example/.well-known/openid-configuration": dial tcp: lookup linear.example on 1.1.1.1:53: no such host`,
			"linear.example was not found. " + address + ", or your network"},
		{"name not found on a Mac", "dial tcp: lookup linear.example: no such host", "linear.example was not found. " + address + ", or your network"},
		{"no answer from the name server", "dial tcp: lookup linear.example on 192.0.2.1:53: read udp 192.0.2.7:5353->192.0.2.1:53: i/o timeout", "This computer could not look up linear.example. Check your network"},
		{"no name server", "dial tcp: lookup linear.example on 192.0.2.1:53: dial udp 192.0.2.1:53: connect: network is unreachable", "This computer could not look up linear.example. Check your network"},
		{"no network", "dial tcp 192.0.2.1:443: connect: network is unreachable", "This computer cannot reach linear. Check your network"},
		{"no route", "dial tcp 192.0.2.1:443: connect: no route to host", "This computer cannot reach linear. Check your network"},
		{"network gone", "dial tcp 192.0.2.1:443: connect: can't assign requested address", "This computer cannot reach linear (can't assign requested address). Check your network"},
		{"network gone during an answer", "decode upstream JSON-RPC: read tcp [2001:db8::7]:52344->[2001:db8::1]:443: read: software caused connection abort", "This computer cannot reach linear (software caused connection abort). Check your network"},
		{"network gone during a stream", "reading upstream SSE response 7: read tcp 192.0.2.7:52344->192.0.2.1:443: read: socket is not connected", "This computer cannot reach linear (socket is not connected). Check your network"},
		{"network gone during a renewal", `refresh token failed (oauth sign-in required): Post "https://linear.example/token": write tcp 192.0.2.7:52344->192.0.2.1:443: write: network dropped connection on reset`,
			"This computer cannot reach linear (network dropped connection on reset). Check your network"},
		{"connection refused", "dial tcp 127.0.0.1:9: connect: connection refused", "linear refused the connection. Check that it runs, and the address with: mcpscope status"},
		{"connection lost", "read tcp 192.0.2.7:52344->192.0.2.1:443: read: connection reset by peer", "linear closed the connection. Try again later"},
		{"no answer at all", "EOF", "linear closed the connection. Try again later"},
		{"HTTP/2 connection lost", "decode upstream JSON-RPC: http2: client connection lost", "linear closed the connection. Try again later"},
		{"HTTP/2 stream lost", "decode upstream JSON-RPC: stream error: stream ID 5; INTERNAL_ERROR; received from peer", "linear closed the connection. Try again later"},
		{"time limit", "context deadline exceeded", "linear did not answer in time. Try again later, or check your network"},
		{"slow connection", "dial tcp 192.0.2.1:443: i/o timeout", "linear did not answer in time. Try again later, or check your network"},
		{"slow encryption", "net/http: TLS handshake timeout", "linear did not answer in time. Try again later, or check your network"},
		{"certificate", "tls: failed to verify certificate: x509: certificate signed by unknown authority",
			"The certificate of linear is not trusted. Check your network, where a proxy or a VPN can replace certificates, and the address with: mcpscope status"},
		{"no encryption", "http: server gave HTTP response to HTTPS client", "linear did not open a secure connection. " + address},
		{"401", "upstream linear HTTP 401", "linear does not accept the sign-in any more" + signIn},
		{"401 without a refresh", "upstream rejected OAuth token", "linear does not accept the sign-in any more" + signIn},
		{"401 for a key", "upstream linear rejected vaulted header (HTTP 401)", "linear does not accept the saved API key. Save a new one with: mcpscope vault set-header linear X-Api-Key --value-stdin"},
		{"403", "upstream linear HTTP 403", "linear does not allow the request (HTTP 403). Check what the account or the key may do there"},
		{"404", "upstream linear HTTP 404", "linear has nothing at this address (HTTP 404). " + address},
		{"429", "upstream linear HTTP 429", "linear got too many requests (HTTP 429). Wait a few minutes"},
		{"500", "upstream linear HTTP 500", "linear has a problem of its own (HTTP 500). Try again later"},
		{"503", "refresh token failed (oauth sign-in required): token endpoint HTTP 503: busy", "linear has a problem of its own (HTTP 503). Try again later"},
		{"504", "upstream linear HTTP 504", "linear did not answer in time (HTTP 504). Try again later"},
		{"redirect", "upstream linear HTTP 308", "linear moved to another address (HTTP 308). " + address},
		{"other status", "upstream linear HTTP 418", "linear did not accept the request (HTTP 418). " + address},
		{"a web page", "decode upstream JSON-RPC: invalid character '<' looking for beginning of value", "linear sent an answer that is not MCP. " + address},
		{"an empty answer", "decode upstream JSON-RPC: EOF", "linear sent an answer that is not MCP. " + address},
		{"not HTTP", `net/http: HTTP/1.x transport connection broken: malformed HTTP response "hi"`, "linear sent an answer that is not MCP. " + address},
		{"half an answer", "reading upstream SSE response 7: EOF", "linear closed the connection. Try again later"},
		{"session", "upstream mcp session expired", "linear ended the session. Try again"},
		{"never signed in", "oauth sign-in required", "linear is signed out. Sign in with: mcpscope login linear"},
		{"ended sign-in", "refresh token failed (oauth sign-in required): token endpoint HTTP 400: invalid_grant", "linear does not accept the sign-in any more" + signIn},
		{"broken sign-in", "refresh token failed (oauth sign-in required): token endpoint response missing access_token", "linear does not accept the sign-in any more" + signIn},
		{"a sign-in without https", "the sign-in leads to file:///etc/hosts, which is not a secure web address",
			"linear sends the sign-in to file:///etc/hosts, which is not a secure web address. " + address},
		{"a registration that would go to another address", `dynamic client registration for linear: Post "https://mcp.linear.example/register": the sign-in leads to https://mcp.linear.example/register/, which is not the address that the server named`,
			"linear sends the sign-in to https://mcp.linear.example/register/, which is not the address that the server named. " + address},
		{"a refresh token that would go to another address", `refresh token failed (oauth sign-in required): Post "https://mcp.linear.example/token": the sign-in leads to http://mcp.linear.example/token, which is not the address that the server named`,
			"linear sends the sign-in to http://mcp.linear.example/token, which is not the address that the server named. " + address},
		{"metadata that lead to this computer", "the sign-in leads to https://127.0.0.1:8443/, which is an address of this computer",
			"linear sends the sign-in to https://127.0.0.1:8443/, which is an address of this computer. " + address},
		{"the sign-in of another server", "the server offers the sign-in of another address, https://mcp.notion.com/mcp",
			"linear offers the sign-in of another address, https://mcp.notion.com/mcp. " + address},
		{"no sign-in page", "oauth discovery failed for https://linear.example/mcp: HTTP 404 from https://linear.example/.well-known/oauth-authorization-server",
			"linear does not say where to sign in (HTTP 404). " + address + ". If it uses an API key, save one with: mcpscope vault set-header linear X-Api-Key --value-stdin"},
		{"another page in its place", "oauth discovery failed for https://linear.example/mcp: HTTP 200 from https://linear.example/.well-known/openid-configuration: invalid character '<' looking for beginning of value",
			"linear does not say where to sign in (HTTP 200). " + address + ". If it uses an API key, save one with: mcpscope vault set-header linear X-Api-Key --value-stdin"},
		{"no registration", "server linear (https://linear.example) does not advertise Dynamic Client Registration (registration_endpoint missing)",
			"linear does not let MCPScope register for a sign-in. Add the client ID that its website gives you to the settings file, as oauth.client_id"},
		{"refused registration", "dynamic client registration for linear: HTTP 403: no", "linear did not let MCPScope register for a sign-in (HTTP 403). Try again later"},
		{"no key", "missing vaulted header secret", "linear needs its API key. Save it with: mcpscope vault set-header linear X-Api-Key --value-stdin"},
		{"no variable", "missing header environment variable", "The service does not have the environment variable with the API key of linear. Set it for the service, and restart the service with: mcpscope service restart"},
		{"command not installed", `exec: "npx": executable file not found in $PATH`, "The command npx is not installed. Install it. If it is installed, restart the service"},
		{"no such file", "fork/exec /opt/tools/server: no such file or directory", "The command /opt/tools/server does not exist, or it needs a program that is not installed. Install what is missing"},
		{"no program", "fork/exec /opt/tools/server: permission denied", "The service may not run /opt/tools/server. Make this file executable"},
		{"other computer", "fork/exec /opt/tools/server: exec format error", "The command of linear did not start: /opt/tools/server: exec format error. Try the command in a terminal"},
		{"command ended at once", "the command ended at once (exit status 1)", "The command of linear ended at once (exit status 1)" + log},
		{"command ended", "the command ended (signal: killed)", "The command of linear ended (signal: killed)" + log},
		{"no session", "the command refused to start a session: needs a license", `linear refused to start a session: "needs a license"` + log},
		{"a wrong list", "json: cannot unmarshal string into Go struct field .Tools of type []daemon.gatewayTool", "linear sent an answer that is not MCP. " + address},
		{"silent command", "the command closed its output", "The command of linear stopped answering" + log},
		{"slow command", "the command did not answer in time", "The command of linear did not answer in time" + log},
		{"refusal", "upstream RPC error -32000: not ready", `linear answered "not ready"`},
		{"refusal that looks like something else", "upstream RPC error -32000: oauth sign-in required", `linear answered "oauth sign-in required"`},
		{"refusal without a text", "upstream RPC error -32000: ", "linear refused the request"},
		{"cancelled", "context canceled", "The agent stopped the request"},
		{"too large", "the answer is larger than 16 MB", "The answer of linear has more than 16 MB. Ask for less"},
		{"another account", "the sign-in changed during the request: context canceled", "The sign-in of linear changed during the request. Try again"},
		{"its own words", keyStore, keyStore},
		{"unknown", "it is " + strings.Repeat("x", 200), `The request to linear failed with "it is ` + strings.Repeat("x", 91) + `..."`},
	} {
		linear := Server{Name: "linear", Header: "X-Api-Key", Log: "/home/person/.mcpscope/logs/stdio-linear.log"}
		if got := linear.Explain(tc.raw).String(); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.what, got, tc.want)
		}
		linear.Log = "" // the command wrote nothing
		if got, want := linear.Explain(tc.raw).String(), strings.Replace(tc.want, log, ". Try the command in a terminal", 1); got != want {
			t.Errorf("%s, without messages:\n got %s\nwant %s", tc.what, got, want)
		}
	}
	// The status knows the address, so nobody has to look for it.
	got := Server{Name: "linear", Address: "https://linear.example/mcp"}.Explain("dial tcp: lookup linear.example: no such host").String()
	if want := "linear.example was not found. Check the address https://linear.example/mcp, or your network"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func onLinux(t *testing.T) {
	was := hasApp
	t.Cleanup(func() { hasApp = was })
	hasApp = false
}

func TestBlocked(t *testing.T) {
	onLinux(t)
	s := Server{Name: "notion"}
	for _, tc := range []struct{ why, mac, linux string }{
		{Paused, "notion is paused everywhere. Open MCPScope and choose Resume for notion, or run: mcpscope resume notion",
			"notion is paused everywhere. Allow it again with: mcpscope resume notion"},
		{Off, "notion is off in web-app. Open MCPScope and turn it on for web-app, or run: mcpscope on notion --repo web-app",
			"notion is off in web-app. Turn it on with: mcpscope on notion --repo web-app"},
		{SignedOut, "notion is signed out. Open MCPScope and choose Sign In for notion, or run: mcpscope login notion",
			"notion is signed out. Sign in with: mcpscope login notion"},
		{KeyMissing, "notion needs its API key. Open MCPScope and choose Enter Key for notion, or run: mcpscope vault set-header notion <header> --value-stdin",
			"notion needs its API key. Save it with: mcpscope vault set-header notion <header> --value-stdin"},
	} {
		for app, want := range map[bool]string{true: tc.mac, false: tc.linux} {
			hasApp = app
			if got := s.Blocked(tc.why, "web-app").String(); got != want {
				t.Errorf("%s, app %v:\n got %s\nwant %s", tc.why, app, got, want)
			}
		}
	}
}

// The name of a tool comes from an agent, and a long one or one with control characters stays harmless.
func TestRefused(t *testing.T) {
	const saveKey = "save one with: mcpscope vault set-header deepwiki <header> --value-stdin"
	for _, tc := range []struct {
		call RefusedCall
		want string
	}{
		{RefusedCall{Method: "tools/call", Tool: "private", HTTPStatus: 401}, "deepwiki refused the tool `private` (HTTP 401). If this tool needs an API key, " + saveKey},
		{RefusedCall{Method: "resources/read", HTTPStatus: 403}, "deepwiki refused the request `resources/read` (HTTP 403). If this request needs an API key, " + saveKey},
		{RefusedCall{Method: "tools/call", Tool: "private", HTTPStatus: 401, OffersSignIn: true}, "deepwiki refused the tool `private` (HTTP 401). Sign in for this tool with: mcpscope login deepwiki"},
		{RefusedCall{Method: "prompts/get", HTTPStatus: 401, OffersSignIn: true}, "deepwiki refused the request `prompts/get` (HTTP 401). Sign in for this request with: mcpscope login deepwiki"},
		{RefusedCall{Method: "tools/call", HTTPStatus: 401}, "deepwiki refused the request `tools/call` (HTTP 401). If this request needs an API key, " + saveKey},
		{RefusedCall{Method: "tools/call", Tool: "{server}\x1b[2J" + strings.Repeat("a", 200), HTTPStatus: 401}, "deepwiki refused the tool `{server} [2J" + strings.Repeat("a", 85) + "...` (HTTP 401). If this tool needs an API key, " + saveKey},
	} {
		if got := (Server{Name: "deepwiki"}).Refused(tc.call).String(); got != tc.want {
			t.Errorf("%+v:\n got %s\nwant %s", tc.call, got, tc.want)
		}
	}
}

// The words that people see are not the names inside the program.
func TestWordsForPeople(t *testing.T) {
	inside := regexp.MustCompile(`(?i)daemon|broker|tier|stdio|kill|vendor|vault|manifest|upstream|menu bar`)
	for _, r := range reasons {
		if text := r.Cause + " " + r.Fix + " " + r.App; inside.MatchString(text) || strings.HasSuffix(r.Cause, ".") || strings.HasSuffix(r.Fix, ".") {
			t.Errorf("not for a person, or with a full stop: %q", text)
		}
	}
}

func TestBlockedGlobalOffersGlobalCommand(t *testing.T) {
	result := Server{Name: "clock"}.Blocked(Off, "@global")
	if result.Command != "mcpscope on clock --global" {
		t.Fatalf("bad recovery command: %s", result.Command)
	}
}
