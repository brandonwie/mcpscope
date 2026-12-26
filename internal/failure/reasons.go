package failure

import "regexp"

// What several reasons have in common.
const (
	login  = "mcpscope login {server}"
	setKey = "mcpscope vault set-header {server} {header} --value-stdin"

	appLogin = "choose Sign In for {server}"
	appKey   = "choose Enter Key for {server}"

	seeLog = "{messages}"
)

var (
	signedOut  = Words{Cause: "{server} is signed out", Fix: "Sign in", Command: login, App: appLogin}
	keyMissing = Words{Cause: "{server} needs its API key", Fix: "Save it", Command: setKey, App: appKey}
	wrongLogin = Words{Cause: "{server} does not accept the sign-in any more", Fix: "Sign in again", Command: login, App: appLogin}
	wrongKey   = Words{Cause: "{server} does not accept the saved API key", Fix: "Save a new one", Command: setKey, App: appKey}
	notMCP     = Words{Cause: "{server} sent an answer that is not MCP", Fix: "Check {address}"}
)

// reasons put the errors of the service into words. The first match wins, and {found} is what the
// parentheses in the pattern found.
var reasons = []struct {
	match *regexp.Regexp
	Words
}{
	// A server writes the text of its own refusal, so nothing after this line can come from there.
	{regexp.MustCompile(`^incomplete tool list: ` + refusal + `-?\d+: (.*)$`), Words{Cause: `{server} stopped listing its tools with "{found}"`, Fix: "Try again later"}},
	{regexp.MustCompile(`^` + refusal + `-?\d+: (.+)$`), Words{Cause: `{server} answered "{found}"`}},
	{regexp.MustCompile(`^` + refusal), Words{Cause: "{server} refused the request"}},
	{regexp.MustCompile(`^the sign-in changed during the request`), Words{Cause: "The sign-in of {server} changed during the request", Fix: "Try again"}},
	{regexp.MustCompile(`^the answer is larger than (\d+ MB)$`), Words{Cause: "The answer of {server} has more than {found}", Fix: "Ask for less"}},
	{regexp.MustCompile(`context canceled$`), Words{Cause: "The agent stopped the request"}},

	// The account or the key.
	{regexp.MustCompile(`^oauth sign-in required$`), signedOut},
	{signInRefused, wrongLogin},
	{keyRefused, wrongKey},
	{regexp.MustCompile(`^missing vaulted header secret$`), keyMissing},
	{regexp.MustCompile(`^missing header environment variable$`), Words{Cause: "The service does not have the environment variable with the API key of {server}",
		Fix: "Set it for the service, and restart the service", Command: "mcpscope service restart"}},
	{regexp.MustCompile(`^the environment variable (\S+) is not set$`), Words{Cause: "The service does not have the environment variable {found}, and {server} needs it",
		Fix: "Set it for the service, and restart the service", Command: "mcpscope service restart"}},

	// The command of a local server.
	{regexp.MustCompile(`^exec: "(.+)": executable file not found`), Words{Cause: "The command {found} is not installed",
		Fix: "Install it. If it is installed, restart the service"}},
	{regexp.MustCompile(`^fork/exec (.+): no such file or directory$`), Words{Cause: "The command {found} does not exist, or it needs a program that is not installed",
		Fix: "Install what is missing"}},
	{regexp.MustCompile(`^fork/exec (.+): permission denied$`), Words{Cause: "The service may not run {found}",
		Fix: "Make this file executable"}},
	{regexp.MustCompile(`^(?:fork/)?exec:? (.+)$`), Words{Cause: "The command of {server} did not start: {found}",
		Fix: "Try the command in a terminal"}},
	{regexp.MustCompile(`^the command ended at once \((.+)\)$`), Words{Cause: "The command of {server} ended at once ({found})", Fix: seeLog}},
	{regexp.MustCompile(`^the command ended \((.+)\)$`), Words{Cause: "The command of {server} ended ({found})", Fix: seeLog}},
	{regexp.MustCompile(`^the command closed its output$`), Words{Cause: "The command of {server} stopped answering", Fix: seeLog}},
	{regexp.MustCompile(`^the command did not answer in time$`), Words{Cause: "The command of {server} did not answer in time", Fix: seeLog}},
	{regexp.MustCompile(`^the command refused to start a session: (.+)$`), Words{Cause: `{server} refused to start a session: "{found}"`, Fix: seeLog}},

	// The way to a remote server.
	{regexp.MustCompile(`lookup (\S+?)\.?(?: on \S+)?: no such host`), Words{Cause: "{found} was not found", Fix: "Check {address}, or your network"}},
	{regexp.MustCompile(`lookup (\S+?)\.?(?: on \S+)?: `), Words{Cause: "This computer could not look up {found}", Fix: "Check your network"}},
	{regexp.MustCompile(`network is (?:unreachable|down)|no route to host|host is down`), Words{Cause: "This computer cannot reach {server}", Fix: "Check your network"}},
	{regexp.MustCompile(`connection refused`), Words{Cause: "{server} refused the connection", Fix: "Check that it runs, and {address}"}},
	{regexp.MustCompile(`x509: |certificate`), Words{Cause: "The certificate of {server} is not trusted",
		Fix: "Check your network, where a proxy or a VPN can replace certificates, and {address}"}},
	{regexp.MustCompile(`tls: |HTTP response to HTTPS client`), Words{Cause: "{server} did not open a secure connection", Fix: "Check {address}"}},

	// The start of a sign-in.
	{regexp.MustCompile(`^(?:refresh token failed \(oauth sign-in required\): |dynamic client registration for \S+: )?the sign-in leads to (.+, which is .+)$`), Words{Cause: "{server} sends the sign-in to {found}", Fix: "Check {address}"}},
	{regexp.MustCompile(`^the server offers the sign-in of another address, (.+)$`), Words{Cause: "{server} offers the sign-in of another address, {found}", Fix: "Check {address}"}},
	{noSignIn, Words{Cause: "{server} does not say where to sign in ({found})",
		Fix: "Check {address}. If it uses an API key, save one", Command: setKey}},
	{regexp.MustCompile(`does not advertise Dynamic Client Registration`), Words{Cause: "{server} does not let MCPScope register for a sign-in",
		Fix: "Add the client ID that its website gives you to the settings file, as oauth.client_id"}},
	{regexp.MustCompile(`^dynamic client registration for .*(HTTP 40[0-6])\b`), Words{Cause: "{server} did not let MCPScope register for a sign-in ({found})",
		Fix: "Try again later"}},

	// What a server answers.
	{regexp.MustCompile(`(HTTP 401)\b`), Words{Cause: "{server} does not accept the sign-in ({found})", Fix: "Sign in again", Command: login, App: appLogin}},
	{regexp.MustCompile(`(HTTP 403)\b`), Words{Cause: "{server} does not allow the request ({found})", Fix: "Check what the account or the key may do there"}},
	{regexp.MustCompile(`(HTTP 4(?:04|10))\b`), Words{Cause: "{server} has nothing at this address ({found})", Fix: "Check {address}"}},
	{regexp.MustCompile(`(HTTP 429)\b`), Words{Cause: "{server} got too many requests ({found})", Fix: "Wait a few minutes"}},
	{regexp.MustCompile(`(HTTP (?:408|504))\b`), Words{Cause: "{server} did not answer in time ({found})", Fix: "Try again later"}},
	{regexp.MustCompile(`(HTTP 5\d\d)\b`), Words{Cause: "{server} has a problem of its own ({found})", Fix: "Try again later"}},
	{regexp.MustCompile(`(HTTP 3\d\d)\b`), Words{Cause: "{server} moved to another address ({found})", Fix: "Check {address}"}},
	{regexp.MustCompile(`(HTTP [1-4]\d\d)\b`), Words{Cause: "{server} did not accept the request ({found})", Fix: "Check {address}"}},
	{regexp.MustCompile(`deadline exceeded|timed? ?out|[Tt]imeout`), Words{Cause: "{server} did not answer in time", Fix: "Try again later, or check your network"}},
	{regexp.MustCompile(`^refresh token failed .*: parse |^refresh token failed .*missing access_token`), wrongLogin},
	{regexp.MustCompile(`^decode upstream JSON-RPC: EOF$`), notMCP},
	{regexp.MustCompile(`connection reset|connection lost|stream error|broken pipe|EOF|closed network connection|closed the connection|server closed`), Words{Cause: "{server} closed the connection", Fix: "Try again later"}},
	{regexp.MustCompile(`session expired`), Words{Cause: "{server} ended the session", Fix: "Try again"}},
	// Every other error of the network. It can end a request in the middle of an answer or of a renewal, so
	// it comes before what these two mean when they fail by themselves.
	{regexp.MustCompile(`(?:dial|read|write) (?:tcp|udp).*: ([^:]+)$`), Words{Cause: "This computer cannot reach {server} ({found})", Fix: "Check your network"}},
	{regexp.MustCompile(`JSON-RPC|SSE|malformed|invalid character|^json: `), notMCP},
	{regexp.MustCompile(`^refresh token failed`), wrongLogin},
}
