package oauth

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// web is a made-up network. Each address has an answer: a text is another address to which it leads, and everything
// else is JSON. The other addresses have nothing.
type web struct {
	answers map[string]any
	status  int // of an answer that leads on

	mu    sync.Mutex
	asked []string
}

func (w *web) RoundTrip(r *http.Request) (*http.Response, error) {
	address := r.URL.Scheme + "://" + r.URL.Host + r.URL.Path
	w.mu.Lock()
	w.asked = append(w.asked, r.Method+" "+address)
	w.mu.Unlock()
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Request: r}
	var body []byte
	switch answer := w.answers[address].(type) {
	case nil:
		resp.StatusCode = http.StatusNotFound
	case string:
		resp.StatusCode = w.status
		resp.Header.Set("Location", answer)
	default:
		body, _ = json.Marshal(answer)
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

func (w *web) got(request string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Contains(w.asked, request)
}

func (w *web) manager(t *testing.T) *Manager {
	t.Helper()
	st, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(st)
	m.HTTPClient.Transport = w
	return m
}

const linear = "https://mcp.linear.example"

// linearWeb is the network with one server that has all parts of its sign-in at its own address.
func linearWeb() *web {
	return &web{status: http.StatusTemporaryRedirect, answers: map[string]any{
		linear + "/.well-known/oauth-protected-resource": map[string]any{"resource": linear + "/mcp", "authorization_servers": []string{linear}},
		linear + "/.well-known/oauth-authorization-server": map[string]any{
			"issuer": linear, "authorization_endpoint": linear + "/authorize", "token_endpoint": linear + "/token", "registration_endpoint": linear + "/register",
		},
		linear + "/register": map[string]any{"client_id": "client-1"},
		linear + "/token":    map[string]any{"access_token": "made-up"},
	}}
}

// back is the browser that returns from the page of a sign-in. It gives the status and the text that the person sees.
func back(t *testing.T, start *LoginStartResult, answer url.Values) (int, string) {
	t.Helper()
	page, err := url.Parse(start.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	answer.Set("state", page.Query().Get("state"))
	resp, err := http.Get(start.RedirectURI + "?" + answer.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	text, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(text)
}

// The next address would get the code with its verifier, the refresh token or the name of the new client, also over a
// connection that everybody can read.
func TestNoPartOfASignInFollowsARedirect(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		for _, to := range []string{"http://mcp.linear.example/in", "https://other.example/in", linear + "/in", "http://127.0.0.1:8787/in"} {
			want := "the sign-in leads to " + to + ", which is not the address that the server named"
			check := func(part string, w *web, text string) {
				t.Helper()
				if !strings.Contains(text, want) {
					t.Errorf("HTTP %d, %s: got %q, want %q", status, part, text, want)
				}
				if w.got("POST "+to) || w.got("GET "+to) {
					t.Errorf("HTTP %d, %s: a request went to %s", status, part, to)
				}
			}
			lead := func(path string) (*web, *Manager) {
				w := linearWeb()
				w.status = status
				w.answers[linear+path], w.answers[to] = to+"?again=1", map[string]any{"client_id": "client-1", "access_token": "made-up"}
				return w, w.manager(t)
			}

			w, m := lead("/register")
			if _, err := m.StartLogin(context.Background(), "linear", linear+"/mcp", true); err == nil {
				t.Errorf("HTTP %d: the sign-in began with the client of %s", status, to)
			} else {
				check("the registration", w, err.Error())
			}

			w, m = lead("/token")
			start, err := m.StartLogin(context.Background(), "linear", linear+"/mcp", true)
			if err != nil {
				t.Fatal(err)
			}
			_, text := back(t, start, url.Values{"code": {"code-1"}})
			check("the code", w, text)
			m.CancelLogin("linear")

			old := TokenRecord{ServerID: "linear", UpstreamURL: linear + "/mcp", AccessToken: "old", RefreshToken: "refresh-1",
				ExpiresAt: time.Now().Add(-time.Hour), TokenEndpoint: linear + "/token", ClientID: "client-1"}
			if err := m.Store.Put(old); err != nil {
				t.Fatal(err)
			}
			if _, err := m.GetValidToken(context.Background(), "linear", linear+"/mcp", false); err == nil {
				t.Errorf("HTTP %d: %s renewed the sign-in", status, to)
			} else {
				check("the refresh token", w, err.Error())
			}
		}
	}
}

// Real servers move their metadata, and nothing of the person is in the question for them.
func TestMetadataFollowAFewRedirects(t *testing.T) {
	const metadata = "/.well-known/oauth-authorization-server"
	for _, tc := range []struct {
		name string
		way  []string
		err  string // or empty when the metadata at the end count
	}{
		{"another path", []string{linear + "/metadata"}, ""},
		{"another server", []string{"https://sign-in.example/metadata"}, ""},
		{"three times", []string{linear + "/1", "https://sign-in.example/2", linear + "/3"}, ""},
		{"four times", []string{linear + "/1", linear + "/2", linear + "/3", linear + "/4"}, linear + "/4, which is one redirect too many"},
		{"without https", []string{"http://mcp.linear.example/metadata"}, "http://mcp.linear.example/metadata, which is not a secure web address"},
		{"without https later", []string{linear + "/1", "http://127.0.0.1:8787/api/v1/servers"}, "http://127.0.0.1:8787/api/v1/servers, which is not a secure web address"},
		{"this computer", []string{"https://127.0.0.1:8443/"}, "https://127.0.0.1:8443/, which is an address of this computer"},
		{"this computer by name", []string{"https://sub.localhost/"}, "https://sub.localhost/, which is an address of this computer"},
		{"this computer with a zone", []string{"https://[::1%25lo0]:8443/"}, "https://[::1%25lo0]:8443/, which is an address of this computer"},
		{"this computer, short IPv4", []string{"https://127.1:8443/"}, "https://127.1:8443/, which is an address of this computer"},
		{"this computer, hex IPv4", []string{"https://0x7f000001:8443/"}, "https://0x7f000001:8443/, which is an address of this computer"},
		{"this computer, decimal IPv4", []string{"https://2130706433:8443/"}, "https://2130706433:8443/, which is an address of this computer"},
		{"this computer, octal IPv4", []string{"https://0177.0.0.1:8443/"}, "https://0177.0.0.1:8443/, which is an address of this computer"},
		{"this computer, zero", []string{"https://0:8443/"}, "https://0:8443/, which is an address of this computer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := linearWeb()
			from, found := linear+metadata, w.answers[linear+metadata]
			for _, next := range tc.way {
				w.answers[from], from = next, next
			}
			w.answers[from] = found
			meta, err := w.manager(t).Discover(context.Background(), linear+"/mcp")
			if tc.err == "" {
				if err != nil || meta.TokenEndpoint != linear+"/token" {
					t.Errorf("got %+v and the error %v", meta, err)
				}
				return
			}
			if w.got("GET " + from) {
				t.Errorf("a request went to %s", from)
			}
			if err == nil || !strings.Contains(err.Error(), "the sign-in leads to "+tc.err) {
				t.Errorf("Discover got the error %v, want %q", err, tc.err)
			}
		})
	}
	t.Run("protected resource metadata to this computer", func(t *testing.T) {
		w := linearWeb()
		w.answers[linear+"/.well-known/oauth-protected-resource/mcp"] = "https://127.0.0.1:8443/prm"
		_, err := w.manager(t).Discover(context.Background(), linear+"/mcp")
		if err == nil || !strings.Contains(err.Error(), "the sign-in leads to https://127.0.0.1:8443/prm, which is an address of this computer") {
			t.Errorf("Discover got %v", err)
		}
	})
}

// A server on this computer has no https, and its sign-in can be here too.
func TestMetadataOfAServerOnThisComputer(t *testing.T) {
	const here = "http://localhost:3000"
	w := &web{status: http.StatusFound, answers: map[string]any{
		here + "/.well-known/oauth-authorization-server": "http://127.0.0.1:4000/metadata",
		"http://127.0.0.1:4000/metadata":                 map[string]any{"issuer": here, "authorization_endpoint": here + "/authorize", "token_endpoint": here + "/token"},
	}}
	if _, err := w.manager(t).Discover(context.Background(), here+"/mcp"); err != nil {
		t.Error(err)
	}
}

// What the public servers say about their sign-ins, in December 2026, with other names. Then the same with bad intent.
func TestWhoseSignInItIs(t *testing.T) {
	const page = "https://honest.example/authorize"
	type says struct{ issuer, page, codes string }
	for _, tc := range []struct {
		name    string
		asks    string // the sign-in server that the server names, or empty
		at      string // where the metadata are
		says    says
		names   bool   // it says that its page names itself in the answer
		iss     string // that the page names
		refused string // "start" or "answer", or empty when the sign-in works
	}{
		{"one address for all", linear, linear + "/.well-known/oauth-authorization-server", says{linear, linear + "/authorize", linear + "/token"}, true, linear, ""},
		{"a slash more", linear, linear + "/.well-known/oauth-authorization-server", says{linear + "/", linear + "/authorize", linear + "/token"}, true, linear + "/", ""},
		{"a page beside the sign-in server", "https://api.figma.example", "https://api.figma.example/.well-known/oauth-authorization-server",
			says{"https://api.figma.example", "https://www.figma.example/oauth", "https://api.figma.example/token"}, true, "https://api.figma.example", ""},
		{"three hosts, and no iss", "https://www.docs.example", "https://www.docs.example/.well-known/oauth-authorization-server",
			says{"https://www.docs.example", "https://www.docs.example/authorize", "https://api.docs-content.example/token"}, false, "", ""},
		{"no word about a sign-in server", "", linear + "/.well-known/oauth-authorization-server",
			says{linear, "https://linear.example/authorize", "https://linear.example/token"}, false, "", ""},
		{"a sign-in server with a path", "https://github.example/login/oauth", "https://github.example/.well-known/oauth-authorization-server/login/oauth",
			says{"https://github.example/login/oauth", "https://github.example/login/oauth/authorize", "https://api.github.example/token"}, true, "https://github.example/login/oauth", ""},
		{"OpenID below the path", "https://sign-in.example/pool", "https://sign-in.example/pool/.well-known/openid-configuration",
			says{"https://sign-in.example/pool", "https://pool.example/authorize", "https://codes.example/token"}, false, "", ""},
		{"only the host answers", "https://sign-in.example/mcp", "https://sign-in.example/.well-known/oauth-authorization-server",
			says{"https://sign-in.example", "https://www.sign-in.example/authorize", "https://sign-in.example/token"}, true, "https://sign-in.example", ""},
		{"an issuer for many customers", "https://login.example/common/v2.0", "https://login.example/common/v2.0/.well-known/openid-configuration",
			says{"https://login.example/{tenantid}/v2.0", "https://login.example/common/authorize", "https://login.example/common/token"}, false, "", ""},
		{"a copy of the metadata of another one", linear, linear + "/.well-known/oauth-authorization-server",
			says{"https://pool.sign-in.example/1", "https://linear.sign-in.example/authorize", "https://linear.sign-in.example/token"}, false, "", ""},
		{"a copy, and the page names itself", linear, linear + "/.well-known/oauth-authorization-server",
			says{"https://sign-in.example/1", "https://sign-in.example/authorize", "https://sign-in.example/token"}, true, "https://sign-in.example/1", ""},
		{"no issuer", linear, linear + "/.well-known/oauth-authorization-server", says{"", linear + "/authorize", linear + "/token"}, false, linear, ""},

		{"the page of another one, and its name", linear, linear + "/.well-known/oauth-authorization-server",
			says{"https://honest.example", page, linear + "/token"}, true, "https://honest.example", "start"},
		{"no issuer, and the page of another one", linear, linear + "/.well-known/oauth-authorization-server", says{"", page, linear + "/token"}, false, "", "start"},
		{"an own page that leads to the one of another server", linear, linear + "/.well-known/oauth-authorization-server",
			says{"https://honest.example", linear + "/authorize", linear + "/token"}, false, "https://honest.example", "answer"},
		{"the page of another one", linear, linear + "/.well-known/oauth-authorization-server", says{linear, page, linear + "/token"}, false, "https://honest.example", "answer"},
		{"no iss, although it says that there is one", linear, linear + "/.well-known/oauth-authorization-server", says{linear, linear + "/authorize", linear + "/token"}, true, "", "answer"},
		{"a path that claims the host's issuer", "https://honest.example/tenant", "https://honest.example/.well-known/oauth-authorization-server/tenant",
			says{"https://honest.example", page, linear + "/token"}, true, "https://honest.example", "start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := map[string]any{"authorization_endpoint": tc.says.page, "token_endpoint": tc.says.codes, "registration_endpoint": linear + "/register"}
			if tc.says.issuer != "" {
				metadata["issuer"] = tc.says.issuer
			}
			if tc.names {
				metadata["authorization_response_iss_parameter_supported"] = true
			}
			w := &web{answers: map[string]any{
				tc.at:                metadata,
				linear + "/register": map[string]any{"client_id": "client-1"},
				tc.says.codes:        map[string]any{"access_token": "made-up"},
			}}
			if tc.asks != "" {
				w.answers[linear+"/.well-known/oauth-protected-resource"] = map[string]any{"authorization_servers": []string{tc.asks}}
			}
			m := w.manager(t)
			start, err := m.StartLogin(context.Background(), "linear", linear+"/mcp", true)
			if tc.refused == "start" {
				if err == nil || !strings.HasPrefix(err.Error(), "the server offers the sign-in of another address, https://honest.example") || w.got("POST "+linear+"/register") {
					t.Fatalf("got the error %v after the requests %q", err, w.asked)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer m.CancelLogin("linear")
			answer := url.Values{"code": {"code-1"}}
			if tc.iss != "" {
				answer.Set("iss", tc.iss)
			}
			status, text := back(t, start, answer)
			if works := tc.refused == ""; (status == http.StatusOK) != works || w.got("POST "+tc.says.codes) != works {
				t.Errorf("HTTP %d: %s, after the requests %q", status, text, w.asked)
			}
		})
	}
}

// A person who says no at the page gets that answer, also from a server that forgets its name there.
func TestANoAtThePageOfTheSignIn(t *testing.T) {
	w := linearWeb()
	w.answers[linear+"/.well-known/oauth-authorization-server"].(map[string]any)["authorization_response_iss_parameter_supported"] = true
	m := w.manager(t)
	start, err := m.StartLogin(context.Background(), "linear", linear+"/mcp", true)
	if err != nil {
		t.Fatal(err)
	}
	if status, text := back(t, start, url.Values{"error": {"access_denied"}}); status != http.StatusBadRequest || !strings.Contains(text, "access_denied") {
		t.Errorf("HTTP %d: %s", status, text)
	}
}

// RFC 9207 forbids a callback that carries more than one iss parameter.
func TestDuplicateIssIsRefused(t *testing.T) {
	w := linearWeb()
	m := w.manager(t)
	start, err := m.StartLogin(context.Background(), "linear", linear+"/mcp", true)
	if err != nil {
		t.Fatal(err)
	}
	defer m.CancelLogin("linear")
	status, text := back(t, start, url.Values{"code": {"code-1"}, "iss": {linear, "https://honest.example"}})
	if status != http.StatusBadRequest || w.got("POST "+linear+"/token") {
		t.Errorf("HTTP %d: %s, requests %q", status, text, w.asked)
	}
}
