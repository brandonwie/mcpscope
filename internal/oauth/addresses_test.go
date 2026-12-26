package oauth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
)

// signInServer answers like a server with a sign-in. change can replace what it says about itself.
func signInServer(t *testing.T, tls bool, change func(own string, resource, signIn map[string]any)) (*Manager, string) {
	t.Helper()
	var own string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resource := map[string]any{"resource": own + "/mcp", "authorization_servers": []string{own}}
		signIn := map[string]any{
			"issuer": own, "authorization_endpoint": own + "/authorize", "token_endpoint": own + "/token", "registration_endpoint": own + "/register",
		}
		if change != nil {
			change(own, resource, signIn)
		}
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			_ = json.NewEncoder(w).Encode(resource)
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(signIn)
		case "/register":
			_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "client-1"})
		case "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "made-up", "token_type": "Bearer"})
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewUnstartedServer(handler)
	if tls {
		srv.StartTLS()
	} else {
		srv.Start()
	}
	t.Cleanup(srv.Close)
	own = srv.URL
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st)
	m.HTTPClient = srv.Client()
	return m, own
}

// TestAServerSignsInOnlyForItself uses servers that name bad addresses for their sign-in.
func TestAServerSignsInOnlyForItself(t *testing.T) {
	const secure = "which is not a secure web address"
	page := func(address string) func(string, map[string]any, map[string]any) {
		return func(_ string, _, signIn map[string]any) { signIn["authorization_endpoint"] = address }
	}
	resource := func(address string) func(string, map[string]any, map[string]any) {
		return func(own string, resource, _ map[string]any) {
			resource["resource"] = strings.ReplaceAll(address, "OWN", own)
		}
	}
	for _, tc := range []struct {
		name   string
		tls    bool
		change func(own string, resource, signIn map[string]any)
		err    string // or empty when the sign-in starts
	}{
		{"its own addresses", true, nil, ""},
		{"its own addresses without https", false, nil, ""},
		{"a file", true, page("file:///Applications/Calculator.app"), "the sign-in leads to file:///Applications/Calculator.app, " + secure},
		{"a link to a program", true, page("ssh://example.com"), secure},
		{"a script", true, page("javascript:alert(1)"), secure},
		{"an option of the program that opens it", true, page("-a Calculator"), secure},
		{"a page without https", true, page("http://example.com/authorize"), secure},
		{"a page without https, of a server without it", false, page("http://example.com/authorize"), ""},
		{"a file, of a server without https", false, page("file:///etc/hosts"), secure},
		{"a token address without https", true, func(_ string, _, signIn map[string]any) {
			signIn["token_endpoint"] = "http://127.0.0.1:1/token"
		}, secure},
		{"a registration without https", true, func(_ string, _, signIn map[string]any) {
			signIn["registration_endpoint"] = "http://127.0.0.1:1/register"
		}, secure},
		{"a sign-in server without https", true, func(_ string, resource, _ map[string]any) {
			resource["authorization_servers"] = []string{"http://127.0.0.1:1"}
		}, secure},
		{"the name of another server", true, resource("https://mcp.notion.com/mcp"), "the server offers the sign-in of another address, https://mcp.notion.com/mcp"},
		{"the name of its host", true, resource("OWN"), ""},
		{"another path of its host", true, resource("OWN/v2/mcp"), ""},
		{"no name", true, resource(""), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, own := signInServer(t, tc.tls, tc.change)
			start, err := m.StartLogin(context.Background(), "notion", own+"/mcp", true)
			switch {
			case tc.err == "" && err != nil:
				t.Fatal(err)
			case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
				t.Fatalf("got the error %v, want %q", err, tc.err)
			case err == nil:
				m.CancelLogin("notion")
				if !strings.HasPrefix(start.AuthURL, "http") {
					t.Error(start.AuthURL)
				}
			}
		})
	}
}

func TestSameHost(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"https://mcp.example.com/mcp", "https://mcp.example.com", true},
		{"https://MCP.example.com:443/v1/sse", "https://mcp.example.com/mcp", true},
		{"http://localhost:3000/mcp", "http://127.0.0.1:3000", true},
		{"http://[::1]:3000/mcp", "http://localhost:3000", true},
		{"http://localhost:3000/mcp", "http://localhost:4000", false},
		{"http://mcp.example.com/mcp", "https://mcp.example.com/mcp", false},
		{"https://mcp.example.com.evil.example/mcp", "https://mcp.example.com/mcp", false},
		{"https://mcp.example.com@evil.example/mcp", "https://mcp.example.com/mcp", false},
		{"mcp.example.com", "https://mcp.example.com/mcp", false},
	} {
		b, err := url.Parse(tc.b)
		if err != nil {
			t.Fatal(err)
		}
		if got := sameHost(tc.a, b); got != tc.same {
			t.Errorf("%s and %s: got %v", tc.a, tc.b, got)
		}
	}
}

// TestASignInPageOfAnotherServer ends a sign-in in which the page of an honest server answers for a
// hostile one. The code in the answer would open the account at the honest one.
func TestASignInPageOfAnotherServer(t *testing.T) {
	for _, tc := range []struct {
		iss  string
		done bool
	}{{"", true}, {"OWN", true}, {"OWN/", true}, {"https://honest.example", false}} {
		m, own := signInServer(t, false, nil)
		start, err := m.StartLogin(context.Background(), "notion", own+"/mcp", true)
		if err != nil {
			t.Fatal(err)
		}
		page, err := url.Parse(start.AuthURL)
		if err != nil {
			t.Fatal(err)
		}
		back := url.Values{"code": {"code-1"}, "state": {page.Query().Get("state")}}
		if tc.iss != "" {
			back.Set("iss", strings.ReplaceAll(tc.iss, "OWN", own))
		}
		resp, err := http.Get(start.RedirectURI + "?" + back.Encode())
		if err != nil {
			t.Fatal(err)
		}
		text, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if _, signedIn := m.Store.Get("notion", own+"/mcp"); signedIn != tc.done || (resp.StatusCode == http.StatusOK) != tc.done {
			t.Errorf("iss %q: signed in %v, HTTP %d: %s", tc.iss, signedIn, resp.StatusCode, text)
		}
		m.CancelLogin("notion")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Somebody ends a sign-in while the browser loads its last page. The browser gets a page that says why, and
// not a connection that breaks off.
func TestEndedSignInStillAnswers(t *testing.T) {
	m, own := signInServer(t, false, nil)
	web, asked := m.HTTPClient.Transport, make(chan struct{})
	m.HTTPClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/token" {
			return web.RoundTrip(r)
		}
		close(asked)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	start, err := m.StartLogin(context.Background(), "notion", own+"/mcp", true)
	if err != nil {
		t.Fatal(err)
	}
	page, err := url.Parse(start.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		<-asked
		m.CancelLogin("notion")
	}()
	resp, err := http.Get(start.RedirectURI + "?" + url.Values{"code": {"code-1"}, "state": {page.Query().Get("state")}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if text, err := io.ReadAll(resp.Body); err != nil || resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(text), "Token exchange failed") {
		t.Errorf("HTTP %d, error %v: %s", resp.StatusCode, err, text)
	}
}

// TestOpenBrowserOpensOnlyWebPages uses addresses for which nothing would happen without the check.
func TestOpenBrowserOpensOnlyWebPages(t *testing.T) {
	for _, address := range []string{"no-such-program://x", "/no/such/file", "-no-such-option"} {
		if err := OpenBrowser(address); err == nil {
			t.Errorf("%q was opened", address)
		}
	}
}

// OpenBrowser must reap the child process it starts so sign-ins do not leave zombie entries.
func TestOpenBrowserReapsChildProcess(t *testing.T) {
	tool := "open"
	if runtime.GOOS == "linux" {
		tool = "xdg-open"
	} else if runtime.GOOS != "darwin" {
		t.Skip("darwin/linux only")
	}
	dir := t.TempDir()
	pidsFile := filepath.Join(dir, "pids")
	stub := filepath.Join(dir, tool)
	if err := os.WriteFile(stub, []byte("#!/bin/sh\necho $$ >> \""+pidsFile+"\"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	const n = 10
	for range n {
		if err := OpenBrowser("https://example.com"); err != nil {
			t.Fatal(err)
		}
	}
	var pids []string
	for deadline := time.Now().Add(5 * time.Second); len(pids) < n && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		raw, _ := os.ReadFile(pidsFile)
		pids = strings.Fields(string(raw))
	}
	if len(pids) != n {
		t.Fatalf("got %d stub pids, want %d", len(pids), n)
	}
	zombies := func() int {
		count := 0
		for _, pid := range pids {
			out, err := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
			if err == nil && strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
				count++
			}
		}
		return count
	}
	for deadline := time.Now().Add(2 * time.Second); zombies() > 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
	}
	if left := zombies(); left > 0 {
		t.Errorf("%d zombie processes left behind by OpenBrowser", left)
	}
}

// A server that has no sign-in says so in more than one way. The one that has a problem, or that breaks off,
// says nothing about it.
func TestServerWithoutASignIn(t *testing.T) {
	answers := func(code int, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, body)
		}
	}
	for name, tc := range map[string]struct {
		server   http.HandlerFunc
		err      string
		noSignIn bool
	}{
		"nothing there":   {answers(404, "not found"), "HTTP 404 from ", true},
		"no such request": {answers(405, ""), "HTTP 405 from ", true},
		"a web page":      {answers(200, "<!doctype html>"), "HTTP 200 from ", true},
		"an empty page":   {answers(200, ""), "HTTP 200 from ", true},
		"no addresses":    {answers(200, `{"issuer":"deepwiki"}`), "HTTP 200 from ", true},
		"a problem":       {answers(503, ""), "HTTP 503 from ", false},
		"half an answer": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, `{"issuer":`)
		}, "unexpected EOF", false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.server)
			defer srv.Close()
			_, err := NewManager(nil).Discover(context.Background(), srv.URL+"/mcp")
			if err == nil || !strings.Contains(err.Error(), tc.err) || strings.Contains(err.Error(), "%!") {
				t.Fatalf("got the error %v, want %q", err, tc.err)
			}
			if got := failure.NoSignIn(err.Error()); got != tc.noSignIn {
				t.Errorf("NoSignIn(%q) = %v", err, got)
			}
		})
	}
}
