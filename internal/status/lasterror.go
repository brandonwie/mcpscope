package status

import (
	"context"
	"regexp"
	"strings"
	"unicode"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// This file reads the error that the daemon keeps for each server. Remote servers write a part
// of these texts, so a pattern for the daemon's own words starts at the beginning of the text.

// refusal starts the error of a request that the server itself refused.
const refusal = "upstream RPC error "

var (
	// signInRefused matches the errors after which only a new sign-in helps. A token server
	// that cannot be reached is not one of them.
	signInRefused = regexp.MustCompile(`^(oauth sign-in required|upstream rejected OAuth token|upstream \S+ HTTP 401)$|^refresh token failed \(oauth sign-in required\): token endpoint (HTTP 40[013]|error)`)
	keyRefused    = regexp.MustCompile(`^upstream \S+ rejected vaulted header`)

	requestURL = regexp.MustCompile(`\b\w+ "https?://(?:[^"\\]|\\.)*": `)
	urlQuery   = regexp.MustCompile(`(?i)(https?://[^\s"'?#]+)[?#][^\s"']*`)
)

// clean makes an error text safe to show. Control characters could move the cursor or hide
// text in a terminal, and the address of a server can hold its key.
func clean(text string) string {
	text = strings.Join(strings.Fields(printable(text)), " ")
	text = requestURL.ReplaceAllString(text, "")
	text = urlQuery.ReplaceAllString(text, "$1")
	text, _ = manifest.RedactText(text)
	return text
}

// printable puts a space where a terminal would act on a character instead of showing it.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, text)
}

// signInState corrects the daemon in one case: it keeps the old tokens after the account
// refused them, and still calls the server signed in.
func signInState(st broker.ServerStatus) string {
	state := st.EffectiveOAuthStatus()
	if state == "authenticated" && signInRefused.MatchString(st.LastError) {
		return "sign_in_required"
	}
	return state
}

// failing reports a last error that can keep agents from using the server. While the server is
// connected and has tools, one request that it refused or that an agent gave up is harmless.
func (row *Server) failing() bool {
	switch {
	case row.LastError == "":
		return false
	case !row.Connected:
		return true
	case row.ToolCount == 0: // agents get nothing from it, unless it has no tools at all
		return !strings.HasPrefix(row.LastError, refusal+"-32601")
	}
	return !strings.HasPrefix(row.LastError, refusal) && !strings.HasSuffix(row.LastError, context.Canceled.Error())
}

// reasons say in plain words why a request failed. The first match wins.
var reasons = []struct {
	match *regexp.Regexp
	words string
}{
	{regexp.MustCompile(`HTTP [1-5]\d\d`), "It answered with {match}"},
	{regexp.MustCompile(`no such host|connection re(fused|set)|no route to host|network is (unreachable|down)|time(d )?out|deadline exceeded|canceled|EOF`), "It did not respond"},
	{regexp.MustCompile(`certificate`), "Its security certificate is not trusted"},
	{regexp.MustCompile(`tls:|HTTPS`), "It did not open a secure connection"},
	{regexp.MustCompile(`JSON-RPC|SSE|malformed`), "It sent an answer that MCPScope cannot read"},
	{regexp.MustCompile(`session expired`), "It ended the session"},
	{regexp.MustCompile(`^refresh token failed`), "It did not renew the sign-in"},
}

// reason starts a sentence that says why the last request failed.
func reason(lastError string) string {
	if _, message, ok := strings.Cut(lastError, ": "); ok && strings.HasPrefix(lastError, refusal) {
		return `It answered "` + shorten(message) + `"`
	}
	for _, r := range reasons {
		if match := r.match.FindString(lastError); match != "" {
			return strings.Replace(r.words, "{match}", match, 1)
		}
	}
	return `It failed with "` + shorten(lastError) + `"`
}

// shorten keeps a quote to about one line.
func shorten(text string) string {
	if chars := []rune(text); len(chars) > 100 {
		return string(chars[:97]) + "..."
	}
	return text
}
