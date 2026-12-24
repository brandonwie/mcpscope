package status

import (
	"fmt"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/broker"
)

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"upstream linear HTTP 502": "upstream linear HTTP 502",
		// The address of a server can hold a key that RedactText does not know.
		`Post "https://mcp.example.com/notion?token=FAKE": EOF`:               "EOF",
		`reading: parse "https://mcp.example.com/notion?key=\"FAKE": no data`: "reading: no data",
		"see https://mcp.example.com/help?token=FAKE for help":                "see https://mcp.example.com/help for help",
		"api_key=abcdefghijklmnop refused":                                    "api_key=[REDACTED] refused",
		// These would clear the screen, set the window title, hide text and turn it around.
		"bad\x1b[2J \x1b]0;owned\a\u009b8m\u202e\r\n answer": "bad [2J ]0;owned 8m answer",
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q, want %q", in, got, want)
		}
	}
}

// A server writes the text after the code, so that text must not look like the daemon's own.
func TestSignInState(t *testing.T) {
	for lastError, want := range map[string]string{
		"oauth sign-in required":        "sign_in_required",
		"upstream rejected OAuth token": "sign_in_required",
		"upstream github HTTP 401":      "sign_in_required",
		"refresh token failed (oauth sign-in required): token endpoint HTTP 400": "sign_in_required",
		"refresh token failed (oauth sign-in required): token endpoint HTTP 503": "authenticated",
		"upstream github HTTP 502":                             "authenticated",
		"upstream RPC error -32000: upstream billing HTTP 401": "authenticated",
		"upstream RPC error -32000: oauth sign-in required":    "authenticated",
	} {
		if got := signInState(broker.ServerStatus{OAuthStatus: "authenticated", LastError: lastError}); got != want {
			t.Errorf("%q: got %s, want %s", lastError, got, want)
		}
	}
}

func TestReason(t *testing.T) {
	long := strings.Repeat("x", 300)
	for in, want := range map[string]string{
		"upstream linear HTTP 502":                           "It answered with HTTP 502",
		"upstream RPC error -32000: not ready":               `It answered "not ready"`,
		"dial tcp: lookup mcp.example.com: no such host":     "It did not respond",
		"context deadline exceeded":                          "It did not respond",
		"http: server gave HTTP response to HTTPS client":    "It did not open a secure connection",
		"tls: failed to verify certificate: x509: unknown":   "Its security certificate is not trusted",
		"decode upstream JSON-RPC: invalid character '<'":    "It sent an answer that MCPScope cannot read",
		"upstream mcp session expired":                       "It ended the session",
		"refresh token failed: token endpoint sent no token": "It did not renew the sign-in",
		long: fmt.Sprintf(`It failed with "%s..."`, long[:97]),
	} {
		if got := reason(in); got != want {
			t.Errorf("reason(%.60q) = %q, want %q", in, got, want)
		}
	}
}
