// Package failure says why a request to a server failed. The service, the status and the commands
// use it, so that one failure has the same words everywhere.
//
// The raw text stays in the JSON for whoever looks for the cause, and Clean makes it safe to show.
// Explain and Blocked turn it into words for a person: what happened, and what helps.
package failure

import (
	"context"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// refusal starts the error of a request that the server itself refused. The server writes the rest
// of that text, so a pattern for the words of the service starts at the beginning.
const refusal = "upstream RPC error "

var (
	signInRefused = regexp.MustCompile(`^(oauth sign-in required|upstream rejected OAuth token|upstream \S+ HTTP 401)$|^refresh token failed \(oauth sign-in required\): token endpoint (HTTP 40[013]|error)`)
	keyRefused    = regexp.MustCompile(`^upstream \S+ rejected vaulted header`)
	noSignIn      = regexp.MustCompile(`^oauth discovery failed .*(HTTP (?:2\d\d|40[0-6]))\b`)
)

// SignInRefused reports an error after which only a new sign-in helps. A token server that cannot
// be reached is not one of them.
func SignInRefused(raw string) bool { return signInRefused.MatchString(raw) }

// KeyRefused reports that the server did not accept the saved key.
func KeyRefused(raw string) bool { return keyRefused.MatchString(raw) }

// NoSignIn reports that a server answered, and has no page where somebody could sign in.
func NoSignIn(raw string) bool { return noSignIn.MatchString(raw) }

// NotMCP reports an answer that is no reply of an MCP server, such as a web page.
func NotMCP(raw string) bool { return Server{}.Explain(raw) == Server{}.words(notMCP, "") }

// Matters reports whether the last error of a server can keep agents from using it. While the
// server is connected and has tools, one request that it refused or that an agent gave up is
// harmless.
func Matters(raw string, connected bool, tools int) bool {
	switch {
	case raw == "":
		return false
	case !connected:
		return true
	case tools == 0: // agents get nothing from it, unless it has no tools at all
		return !strings.HasPrefix(raw, refusal+"-32601")
	}
	return !strings.HasPrefix(raw, refusal) && !strings.HasSuffix(raw, context.Canceled.Error())
}

var (
	// A colour is several characters, and its last letter would make a key after it another word.
	escapes    = regexp.MustCompile(`\x1b\][^\x07\x1b]{0,200}(?:\x07|\x1b\\)|(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]|\x1b[ -/]*[0-~]`)
	requestURL = regexp.MustCompile(`\b\w+ "https?://(?:[^"\\]|\\.)*": `)
	urlQuery   = regexp.MustCompile(`(?i)(https?://[^\s"'?#]+)[?#][^\s"']*`)
	// The port on this computer is another one for each connection, so it would make one failure
	// look like many.
	ownPort = regexp.MustCompile(`(?:\d+(?:\.\d+){3}|\[[^\s\]]*\]):\d+->`)
)

// lastClean holds the newest result of Clean. A server that is down gives the same error to every
// request, and each error is needed more than once.
var lastClean atomic.Pointer[[2]string]

// Clean makes an error text safe to show and to store. Control characters could move the cursor or
// hide text in a terminal, and the address of a server can hold its key.
func Clean(raw string) string {
	if last := lastClean.Load(); last != nil && last[0] == raw {
		return last[1]
	}
	text := escapes.ReplaceAllString(start(raw), " ")
	text = strings.Join(strings.Fields(Printable(text)), " ")
	text = requestURL.ReplaceAllString(text, "")
	text = urlQuery.ReplaceAllString(text, "$1")
	text = ownPort.ReplaceAllString(text, "")
	text = redact(text)
	lastClean.Store(&[2]string{raw, text})
	return text
}

// start cuts off the end of a very long text, such as a whole web page. It cuts between two words,
// because half a key does not look like one.
func start(text string) string {
	const longest = 4 << 10
	if len(text) <= longest {
		return text
	}
	end := strings.LastIndexFunc(text[:longest], func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_.~+/=", r)
	})
	if end < 0 {
		end = longest
	}
	return text[:end]
}

const redacted = "[REDACTED]"

// Hide hides keys that the service sent itself. A server can repeat them in its answer, and Clean
// knows only the keys that look like one.
func Hide(text string, keys ...string) string {
	const shortest = 8 // a shorter value is no key, but it can be a part of any word
	var forms []string
	for _, key := range keys {
		if len(key) >= shortest { // also as a web form holds it, and as some programs write JSON
			forms = append(forms, key, url.QueryEscape(key), strings.ReplaceAll(key, "/", `\/`))
		}
	}
	// One of them can be a part of another one, such as a token of "Bearer <token>".
	slices.SortFunc(forms, func(a, b string) int { return len(b) - len(a) })
	for _, form := range forms {
		text = strings.ReplaceAll(text, form, redacted)
	}
	return text
}

// redact leaves its own mark alone, because the service and the status both clean a text.
func redact(text string) string {
	parts := strings.Split(text, redacted)
	for i, part := range parts {
		parts[i], _ = manifest.RedactText(part)
	}
	return strings.Join(parts, redacted)
}

// Printable puts a space where a terminal would act on a character instead of showing it.
func Printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, text)
}

// Address returns the address of a server for people. A value in its query can be a key.
func Address(url string) string {
	url, _, _ = strings.Cut(url, "#")
	place, query, _ := strings.Cut(url, "?")
	if query == "" {
		return place
	}
	params := strings.Split(query, "&")
	for i, param := range params {
		if name, _, ok := strings.Cut(param, "="); ok {
			params[i] = name + "=" + redacted
		} else {
			params[i] = redacted
		}
	}
	return place + "?" + strings.Join(params, "&")
}

// Server is what the words can name.
type Server struct {
	Name    string // its name in the catalog
	Address string // the address of a remote server, or empty to say where to find it
	Header  string // the header that holds its key, or empty when nobody looked
	Log     string // the file with the messages of its command, or empty when there are none
}

// MayHaveWorked warns against repeating a change after losing its answer.
const MayHaveWorked = "The request may have worked, so check before you repeat it"

// Words is a failure for a person.
type Words struct {
	Cause   string // what happened, such as "linear did not answer in time"
	Fix     string // what helps, such as "Try again later", or empty when nothing does
	Command string // the command that does it, or empty
	App     string // the same in the app, such as "choose Sign In for linear", or empty
}

// hasApp is false on Linux, where nothing may name the app.
var hasApp = runtime.GOOS == "darwin"

// String says the cause first, and then what to do.
func (w Words) String() string {
	switch {
	case w.App != "" && hasApp:
		return w.Cause + ". Open MCPScope and " + w.App + ", or run: " + w.Command
	case w.Command != "":
		return w.Cause + ". " + w.Fix + " with: " + w.Command
	case w.Fix != "":
		return w.Cause + ". " + w.Fix
	}
	return w.Cause
}

// The reasons for which MCPScope itself refuses a request.
const (
	Paused     = "paused"
	Off        = "off"
	SignedOut  = "signed_out"
	KeyMissing = "key_missing"
)

// Blocked says why MCPScope refused a request from repo.
func (s Server) Blocked(why, repo string) Words {
	switch why {
	case Paused:
		return Words{Cause: s.Name + " is paused everywhere", Fix: "Allow it again",
			Command: "mcpscope resume " + s.Name, App: "choose Resume for " + s.Name}
	case Off:
		if repo == manifest.GlobalScope {
			return Words{Cause: "Global is off for " + s.Name, Fix: "Turn Global on",
				Command: "mcpscope on " + s.Name + " --global", App: "turn on " + s.Name + " in Global"}
		}
		return Words{Cause: s.Name + " is off in " + repo, Fix: "Turn it on",
			Command: "mcpscope on " + s.Name + " --repo " + repo, App: "turn it on for " + repo}
	case KeyMissing:
		return s.words(keyMissing, "")
	}
	return s.words(signedOut, "")
}

// Explain says why a request to the server failed. raw is the text of the error.
func (s Server) Explain(raw string) Words {
	text := Clean(raw)
	if strings.HasPrefix(text, "MCPScope ") { // its own words say what helps
		return Words{Cause: text}
	}
	for _, r := range reasons {
		if m := r.match.FindStringSubmatch(text); m != nil {
			return s.words(r.Words, strings.Join(m[1:], ""))
		}
	}
	return s.words(Words{Cause: `The request to {server} failed with "{found}"`}, text)
}

// words fills in the {names}.
func (s Server) words(w Words, found string) Words {
	address, header := "the address with: mcpscope status", s.Header
	if s.Address != "" {
		address = "the address " + s.Address
	}
	if header == "" {
		header = "<header>"
	}
	messages := "Try the command in a terminal"
	if s.Log != "" {
		messages = "Read its messages in " + strings.Replace(manifest.ContractHome(s.Log), "$HOME", "~", 1)
	}
	fill := strings.NewReplacer("{server}", s.Name, "{address}", address, "{header}", header,
		"{messages}", messages, "{found}", shorten(found)).Replace
	return Words{Cause: fill(w.Cause), Fix: fill(w.Fix), Command: fill(w.Command), App: fill(w.App)}
}

// shorten keeps a quote to about one line.
func shorten(text string) string {
	if chars := []rune(text); len(chars) > 100 {
		return string(chars[:97]) + "..."
	}
	return text
}
