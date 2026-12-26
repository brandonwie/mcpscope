package oauth

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/version"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrAuthRequired signals that no usable token is stored and browser login is needed.
var ErrAuthRequired = errors.New("oauth sign-in required")

// ErrAccountChanged ends a request during which somebody signed out or in again. Like every other
// cancelled request, it says nothing about the server.
var ErrAccountChanged = fmt.Errorf("the sign-in changed during the request: %w", context.Canceled)

// ASMetadata holds discovered OAuth 2.1 Authorization Server endpoints (RFC 8414 / RFC 9728).
type ASMetadata struct {
	Issuer                  string   `json:"issuer"`
	AuthorizationEndpoint   string   `json:"authorization_endpoint"`
	TokenEndpoint           string   `json:"token_endpoint"`
	RegistrationEndpoint    string   `json:"registration_endpoint,omitempty"`
	ScopesSupported         []string `json:"scopes_supported,omitempty"`
	CodeChallengeMethods    []string `json:"code_challenge_methods_supported,omitempty"`
	NamesIssuer             bool     `json:"authorization_response_iss_parameter_supported,omitempty"`
	Resource                string   `json:"-"`
	ResourceScopesSupported []string `json:"-"`
	asked                   string   // the address that the issuer has to be, see fits
}

// LoginStartResult is returned immediately when a browser PKCE OAuth login is initiated.
type LoginStartResult struct {
	ServerID      string `json:"server_name"`
	AuthURL       string `json:"auth_url"`
	RedirectURI   string `json:"redirect_uri"`
	BrowserOpened bool   `json:"browser_opened"`
	Message       string `json:"message"`
}

type refreshCall struct {
	done  chan struct{}
	token string
	err   error
}

// LoginOptions customizes an OAuth 2.1 PKCE login flow.
// When ClientID is provided, RFC 7591 Dynamic Client Registration is skipped and
// the configured public client ID + optional fixed loopback callback port are used.
type LoginOptions struct {
	NoBrowser    bool
	ClientID     string
	CallbackPort int
	CallbackPath string
	Scopes       []string
	// Wanted tells whether the settings still have the server as it was at the start. A sign-in asks before each step, also
	// with the lock of the key store. Nil says yes.
	Wanted func() bool
}

// Manager coordinates OAuth 2.1 discovery, PKCE browser login, and singleflight token refresh.
type Manager struct {
	Store       *Store
	HTTPClient  *http.Client
	OnAuthReady func(serverID string)

	mu            sync.Mutex
	refreshFlight map[string]*refreshCall
	activeLogins  map[string][]*pendingLogin // by server, the oldest first
	closed        bool
	pages         sync.WaitGroup // of the sign-ins, until the browser has the last one
}

// NewManager creates an OAuth manager backed by store.
func NewManager(store *Store) *Manager {
	return &Manager{
		Store:         store,
		HTTPClient:    &http.Client{Timeout: 15 * time.Second},
		refreshFlight: map[string]*refreshCall{},
		activeLogins:  map[string][]*pendingLogin{},
	}
}

var resourceMetaHeaderRe = regexp.MustCompile(`(?i)resource_metadata="([^"]+)"`)

// Discover resolves RFC 9728 Protected Resource Metadata and RFC 8414 Authorization Server Metadata.
func (m *Manager) Discover(ctx context.Context, upstreamURL string) (*ASMetadata, error) {
	u, err := url.Parse(upstreamURL)
	if err != nil {
		return nil, fmt.Errorf("parse upstream url: %w", err)
	}
	origin := u.Scheme + "://" + u.Host

	// 1. Try probing the MCP endpoint for a 401 WWW-Authenticate resource_metadata hint.
	var prmCandidates []string
	if hint := m.probeResourceMetadataHint(ctx, upstreamURL); hint != "" && checkAddress(hint, u) == nil {
		prmCandidates = append(prmCandidates, hint)
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	if cleanPath != "" && cleanPath != "/" {
		prmCandidates = append(prmCandidates, origin+"/.well-known/oauth-protected-resource"+cleanPath)
	}
	prmCandidates = append(prmCandidates, origin+"/.well-known/oauth-protected-resource")

	var authServerBase string
	var resourceVal = upstreamURL
	var prmScopes []string

	for _, prmURL := range prmCandidates {
		var prm struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
			ScopesSupported      []string `json:"scopes_supported"`
		}
		err := m.getJSON(ctx, prmURL, &prm)
		var bad refusedAddress
		if errors.As(err, &bad) {
			return nil, bad
		}
		if err == nil && len(prm.AuthorizationServers) > 0 {
			authServerBase = strings.TrimRight(prm.AuthorizationServers[0], "/")
			if err := checkAddress(authServerBase, u); err != nil {
				return nil, err
			}
			if prm.Resource != "" {
				// A server speaks only for itself (RFC 9728, 3.3). Else it could get a sign-in to another one.
				if !sameHost(prm.Resource, u) {
					return nil, fmt.Errorf("the server offers the sign-in of another address, %s", prm.Resource)
				}
				resourceVal = prm.Resource
			}
			prmScopes = prm.ScopesSupported
			break
		}
	}

	if authServerBase == "" {
		authServerBase = origin
	}

	// 2. Fetch RFC 8414 / OIDC authorization server metadata.
	asURL, err := url.Parse(authServerBase)
	if err != nil {
		return nil, fmt.Errorf("parse auth server %s: %w", authServerBase, err)
	}
	asOrigin := asURL.Scheme + "://" + asURL.Host
	asPath := strings.TrimRight(asURL.Path, "/")

	var asCandidates []string
	if asPath != "" && asPath != "/" {
		asCandidates = append(asCandidates,
			asOrigin+"/.well-known/oauth-authorization-server"+asPath,
			asOrigin+"/.well-known/openid-configuration"+asPath,
			authServerBase+"/.well-known/oauth-authorization-server",
			authServerBase+"/.well-known/openid-configuration",
		)
	}
	asCandidates = append(asCandidates,
		asOrigin+"/.well-known/oauth-authorization-server",
		asOrigin+"/.well-known/openid-configuration",
	)

	var lastErr error
	for _, cand := range asCandidates {
		var meta ASMetadata
		err := m.getJSON(ctx, cand, &meta)
		var bad refusedAddress
		if errors.As(err, &bad) {
			return nil, bad
		}
		if err == nil && meta.AuthorizationEndpoint != "" && meta.TokenEndpoint != "" {
			for _, address := range []string{meta.AuthorizationEndpoint, meta.TokenEndpoint, meta.RegistrationEndpoint} {
				if err := checkAddress(address, u); address != "" && err != nil {
					return nil, err
				}
			}
			originOnly := cand == asOrigin+"/.well-known/oauth-authorization-server" || cand == asOrigin+"/.well-known/openid-configuration"
			if meta.asked = authServerBase; originOnly && sameIssuer(meta.Issuer, asOrigin) { // only the host has an answer
				meta.asked = asOrigin
			}
			// These metadata are of another server (RFC 8414, 3.3). Some servers hand out such a copy, and then the code goes
			// back to the host of the page that gives it.
			page, err := url.Parse(meta.AuthorizationEndpoint)
			if err != nil || !sameIssuer(meta.Issuer, meta.asked) && !sameHost(meta.TokenEndpoint, page) {
				return nil, fmt.Errorf("the server offers the sign-in of another address, %s", cmp.Or(meta.Issuer, meta.AuthorizationEndpoint))
			}
			meta.Resource = resourceVal
			meta.ResourceScopesSupported = prmScopes
			return &meta, nil
		} else if lastErr = err; err == nil {
			lastErr = fmt.Errorf("HTTP 200 from %s: no addresses for a sign-in", cand)
		}
	}
	return nil, fmt.Errorf("oauth discovery failed for %s: %w", upstreamURL, lastErr)
}

// checkAddress refuses an address of a sign-in that is no web address with https. The server names
// these addresses, so each one could be anything: a file, or a link that starts a program of this
// computer. Only a server that has no https itself may name addresses without it, and only one on
// this computer may name others here.
// refusedAddress is an error for a sign-in address or redirect that MCPScope refuses to follow or open.
type refusedAddress string

func (e refusedAddress) Error() string { return string(e) }

func checkAddress(raw string, server *url.URL) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || server.Scheme != "http") {
		return refusedAddress(fmt.Sprintf("the sign-in leads to %s, which is not a secure web address", raw))
	}
	if isHere(u) && !isHere(server) {
		return refusedAddress(fmt.Sprintf("the sign-in leads to %s, which is an address of this computer", raw))
	}
	return nil
}

// isHere tells whether an address is on this computer, including IPv6 zones and short IPv4 forms that resolvers accept.
func isHere(u *url.URL) bool {
	name := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if name == "localhost" || strings.HasSuffix(name, ".localhost") {
		return true
	}
	if addr, err := netip.ParseAddr(name); err == nil {
		a := addr.Unmap()
		return a.IsLoopback() || a.IsUnspecified()
	}
	if addr, ok := parseLegacyIPv4(name); ok {
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	return false
}

// parseLegacyIPv4 parses 1- to 4-part decimal, octal or hex IPv4 forms (inet_aton) such as 127.1 or 0x7f000001.
func parseLegacyIPv4(name string) (netip.Addr, bool) {
	parts := strings.Split(name, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	var nums [4]uint64
	for i, p := range parts {
		if p == "" || strings.ContainsAny(p, "+-_") {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(p, 0, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		nums[i] = v
	}
	var v uint32
	switch len(parts) {
	case 1:
		v = uint32(nums[0])
	case 2:
		if nums[0] > 0xff || nums[1] > 0xffffff {
			return netip.Addr{}, false
		}
		v = uint32(nums[0]<<24 | nums[1])
	case 3:
		if nums[0] > 0xff || nums[1] > 0xff || nums[2] > 0xffff {
			return netip.Addr{}, false
		}
		v = uint32(nums[0]<<24 | nums[1]<<16 | nums[2])
	case 4:
		if nums[0] > 0xff || nums[1] > 0xff || nums[2] > 0xff || nums[3] > 0xff {
			return netip.Addr{}, false
		}
		v = uint32(nums[0]<<24 | nums[1]<<16 | nums[2]<<8 | nums[3])
	}
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}), true
}

// sameIssuer compares two names of a sign-in server. Some have a slash at the end in one place only.
func sameIssuer(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

// fits tells whether the page that answers with this iss is the one of this sign-in (RFC 9207). A hostile server can
// name the page of another one, or lead on to it, and would get the code here that opens the account there. So iss is
// the address that MCPScope asked. In a copy of the metadata of another server it is that one, and it gets the code.
func (meta *ASMetadata) fits(iss string) bool {
	if iss == "" {
		return !meta.NamesIssuer
	}
	owner, err := url.Parse(iss)
	return sameIssuer(iss, meta.asked) || err == nil && sameIssuer(iss, meta.Issuer) && sameHost(meta.TokenEndpoint, owner)
}

// sameHost tells whether an address belongs to the host of the server. localhost has more names than one.
func sameHost(raw string, server *url.URL) bool {
	host := func(u *url.URL) string {
		name, port := strings.ToLower(u.Hostname()), u.Port()
		if isHere(u) {
			name = "localhost"
		}
		if port == "" {
			port = u.Scheme
		}
		port = strings.NewReplacer("https", "443", "http", "80").Replace(port)
		return u.Scheme + " " + name + " " + port
	}
	u, err := url.Parse(raw)
	return err == nil && host(u) == host(server)
}

// send sends a request of a sign-in. Only a question for metadata (GET) follows a redirect, because real servers move
// them. The next address would also get what is in every other request, such as a code or a refresh token.
func (m *Manager) send(req *http.Request) (*http.Response, error) {
	client := *m.HTTPClient
	client.CheckRedirect = func(next *http.Request, before []*http.Request) error {
		to := (&url.URL{Scheme: next.URL.Scheme, Host: next.URL.Host, Path: next.URL.Path, RawPath: next.URL.RawPath}).String() // the rest can have the code in it
		switch {
		case req.Method != http.MethodGet:
			return refusedAddress(fmt.Sprintf("the sign-in leads to %s, which is not the address that the server named", to))
		case len(before) > 3:
			return refusedAddress(fmt.Sprintf("the sign-in leads to %s, which is one redirect too many", to))
		}
		return checkAddress(to, before[len(before)-1].URL)
	}
	return client.Do(req)
}

func (m *Manager) probeResourceMetadataHint(ctx context.Context, upstreamURL string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, upstreamURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"mcpscope","version":"`+version.Version+`"}}}`))
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := m.send(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if hdr := resp.Header.Get("WWW-Authenticate"); hdr != "" {
		if m := resourceMetaHeaderRe.FindStringSubmatch(hdr); len(m) == 2 {
			return m[1]
		}
	}
	return ""
}

func (m *Manager) getJSON(ctx context.Context, target string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := m.send(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, target)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil { // such as a web page
		return fmt.Errorf("HTTP %d from %s: %w", resp.StatusCode, target, err)
	}
	return nil
}

// StartLogin initiates an OAuth 2.1 PKCE S256 browser login (using either RFC 7591
// Dynamic Client Registration or a configured static public client ID) and binds a
// loopback callback listener to finish token exchange asynchronously.
func (m *Manager) StartLogin(ctx context.Context, serverID, upstreamURL string, noBrowser bool) (*LoginStartResult, error) {
	return m.StartLoginWithOptions(ctx, serverID, upstreamURL, LoginOptions{NoBrowser: noBrowser})
}

// StartLoginWithOptions initiates an OAuth 2.1 PKCE S256 browser login with explicit static client or DCR options.
func (m *Manager) StartLoginWithOptions(ctx context.Context, serverID, upstreamURL string, opts LoginOptions) (_ *LoginStartResult, err error) {
	login, older, err := m.begin(serverID, opts.Wanted)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { login.end(context.Cause(ctx)) }) // until it waits for the browser
	defer stop()
	defer func() {
		if err != nil {
			login.end(err)
			err = context.Cause(login.ctx) // who ended it, and not the request that failed because of that
		}
	}()
	meta, err := m.Discover(login.ctx, upstreamURL)
	if err != nil {
		return nil, err
	}
	staticClientID := strings.TrimSpace(opts.ClientID)
	if staticClientID == "" && meta.RegistrationEndpoint == "" {
		return nil, fmt.Errorf("server %s (%s) does not advertise Dynamic Client Registration (registration_endpoint missing; configure oauth.client_id for static public PKCE clients)", serverID, meta.Issuer)
	}
	// Before a person signs in for nothing. A server that needs no sign-in has its own answer above.
	if err := m.Store.CanSave(); err != nil {
		return nil, fmt.Errorf("MCPScope did not start this sign-in, because it could not save it: %w", err)
	}

	// Bind loopback callback listener (fixed port when configured for static OAuth apps, else ephemeral).
	listenAddr := "127.0.0.1:0"
	if opts.CallbackPort > 0 {
		listenAddr = fmt.Sprintf("127.0.0.1:%d", opts.CallbackPort)
	}
	endOlder := func() {
		for _, l := range older {
			l.end(newerLogin)
		}
	}
	var boundPort int
	if err := login.step(func() error {
		if opts.CallbackPort > 0 { // an older sign-in to this server can have this port
			endOlder()
		}
		ln4, err := net.Listen("tcp4", listenAddr)
		if err != nil {
			return fmt.Errorf("bind oauth callback listener (%s): %w", listenAddr, err)
		}
		login.listeners = append(login.listeners, ln4)
		boundPort = ln4.Addr().(*net.TCPAddr).Port

		// Also listen on IPv6 loopback [::1]:<port> when using localhost redirect URIs so browsers
		// preferring IPv6 localhost connect with zero fallback latency.
		if opts.CallbackPort > 0 {
			if ln6, err6 := net.Listen("tcp6", fmt.Sprintf("[::1]:%d", boundPort)); err6 == nil {
				login.listeners = append(login.listeners, ln6)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	cbPath := strings.TrimSpace(opts.CallbackPath)
	if cbPath == "" {
		if opts.CallbackPort > 0 || staticClientID != "" {
			cbPath = "/callback"
		} else {
			cbPath = "/oauth/callback"
		}
	}
	var redirectURI string
	if opts.CallbackPort > 0 || staticClientID != "" {
		redirectURI = fmt.Sprintf("http://localhost:%d%s", boundPort, cbPath)
	} else {
		redirectURI = fmt.Sprintf("http://127.0.0.1:%d%s", boundPort, cbPath)
	}

	clientID := staticClientID
	if clientID == "" {
		// Perform Dynamic Client Registration (RFC 7591).
		clientID, err = m.registerClient(login.ctx, meta.RegistrationEndpoint, redirectURI)
		if err != nil {
			return nil, fmt.Errorf("dynamic client registration for %s: %w", serverID, err)
		}
	}

	verifier, challenge, err := generatePKCE()
	if err != nil {
		return nil, err
	}
	state, err := randomURLSafe(24)
	if err != nil {
		return nil, err
	}

	authU, err := url.Parse(meta.AuthorizationEndpoint)
	if err != nil {
		return nil, err
	}
	q := authU.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	if meta.Resource != "" {
		q.Set("resource", meta.Resource)
	}
	scopes := opts.Scopes
	if len(scopes) == 0 {
		scopes = meta.ResourceScopesSupported
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	authU.RawQuery = q.Encode()
	authURL := authU.String()

	time.AfterFunc(5*time.Minute, func() { login.end(tooLate) })
	mux := http.NewServeMux()
	var finishOnce sync.Once

	cbHandler := func(w http.ResponseWriter, r *http.Request) {
		gotState := r.URL.Query().Get("state")
		if gotState != state {
			http.Error(w, "Invalid OAuth state parameter.", http.StatusBadRequest)
			return
		}
		if errCode := r.URL.Query().Get("error"); errCode != "" {
			desc := r.URL.Query().Get("error_description")
			http.Error(w, fmt.Sprintf("OAuth error: %s (%s)", errCode, desc), http.StatusBadRequest)
			login.end(nil)
			return
		}
		issValues := r.URL.Query()["iss"]
		iss := ""
		if len(issValues) == 1 {
			iss = issValues[0]
		}
		if len(issValues) > 1 || !meta.fits(iss) {
			why := "This sign-in page belongs to another server"
			if len(issValues) == 0 || len(issValues) == 1 && iss == "" {
				why = "This sign-in page does not say which server it belongs to, although its server promised that"
			}
			http.Error(w, why+", so MCPScope did not finish the sign-in.", http.StatusBadRequest)
			login.end(nil)
			return
		}
		code := r.URL.Query().Get("code")
		if code == "" {
			http.Error(w, "Missing authorization code.", http.StatusBadRequest)
			return
		}
		var rec *TokenRecord
		var exchErr error
		finishOnce.Do(func() {
			rec, exchErr = m.exchangeCode(login.ctx, meta, serverID, upstreamURL, clientID, redirectURI, code, verifier)
		})
		if exchErr != nil {
			login.end(exchErr)
			http.Error(w, fmt.Sprintf("Token exchange failed: %v", context.Cause(login.ctx)), http.StatusBadGateway)
			return
		}
		if rec == nil {
			http.Error(w, "OAuth callback already processed.", http.StatusOK)
			return
		}
		saveErr := m.Store.newSignIn(login.ctx, func(vault *Writer) error {
			return login.step(func() error { return vault.put(*rec) })
		})
		if errors.As(saveErr, new(Ended)) {
			http.Error(w, saveErr.Error(), http.StatusConflict)
			return
		}
		if saveErr != nil {
			// With `login --ssh`, the browser is on another computer, where the command in this text would do harm.
			at := ""
			if name, err := os.Hostname(); err == nil {
				at = " on " + name
			}
			http.Error(w, fmt.Sprintf("MCPScope%s could not save this sign-in: %v", at, saveErr), http.StatusInternalServerError)
			login.end(saveErr)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, `<!doctype html><html><body style="font-family:-apple-system,sans-serif;max-width:460px;margin:64px auto;text-align:center;">
<h2>MCPScope Signed In</h2>
<p><strong>%s</strong> is now authenticated once for Claude Code, Codex CLI, AGY, and OpenCode.</p>
<p style="color:#666;">You can close this tab.</p>
</body></html>`, htmlEscape(serverID))
		if m.OnAuthReady != nil {
			go m.OnAuthReady(serverID)
		}
		time.AfterFunc(500*time.Millisecond, func() { login.end(nil) })
	}
	mux.HandleFunc(cbPath, cbHandler)
	if cbPath != "/callback" {
		mux.HandleFunc("/callback", cbHandler)
	}
	if cbPath != "/oauth/callback" {
		mux.HandleFunc("/oauth/callback", cbHandler)
	}

	login.pages.Handler = mux
	for _, ln := range login.listeners {
		go func() {
			_ = login.pages.Serve(ln)
		}()
	}

	browserOpened := false
	if err := login.step(func() error {
		endOlder() // and not before, because until here the server can refuse this one
		browserOpened = !opts.NoBrowser && OpenBrowser(authURL) == nil
		return nil
	}); err != nil {
		return nil, err
	}

	return &LoginStartResult{
		ServerID:      serverID,
		AuthURL:       authURL,
		RedirectURI:   redirectURI,
		BrowserOpened: browserOpened,
		Message:       fmt.Sprintf("OAuth sign-in started for %s. Complete authentication in your browser.", serverID),
	}, nil
}

func (m *Manager) registerClient(ctx context.Context, regEndpoint, redirectURI string) (string, error) {
	payload := map[string]any{
		"client_name":                "MCPScope",
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, regEndpoint, bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := m.send(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		ClientID string `json:"client_id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ClientID == "" {
		return "", fmt.Errorf("registration response missing client_id")
	}
	return out.ClientID, nil
}

type tokenResponse struct {
	OK               *bool   `json:"ok,omitempty"`
	Error            string  `json:"error,omitempty"`
	ErrorDescription string  `json:"error_description,omitempty"`
	AccessToken      string  `json:"access_token"`
	RefreshToken     string  `json:"refresh_token"`
	TokenType        string  `json:"token_type"`
	ExpiresIn        seconds `json:"expires_in"`
	Scope            string  `json:"scope"`
	AuthedUser       *struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		TokenType    string  `json:"token_type"`
		ExpiresIn    seconds `json:"expires_in"`
		Scope        string  `json:"scope"`
	} `json:"authed_user,omitempty"`
}

// seconds is how long an access token is good, or zero when the server does not tell it. Some servers
// write the number as text or with a fraction.
type seconds int64

// UnmarshalJSON never fails, because an odd number is no reason to lose the tokens next to it.
func (s *seconds) UnmarshalJSON(raw []byte) error {
	const century = 100 * 365 * 24 * 60 * 60 // many more seconds do not fit into a time.Duration
	if n, err := strconv.ParseFloat(strings.Trim(string(raw), `" `), 64); err == nil && n > 0 {
		*s = seconds(min(n, century))
	}
	return nil
}

// expiry is the end of the new access token, or zero when the server does not tell it.
func (tr *tokenResponse) expiry() time.Time {
	if tr.ExpiresIn == 0 {
		return time.Time{}
	}
	return time.Now().Round(0).UTC().Add(time.Duration(tr.ExpiresIn) * time.Second)
}

func (m *Manager) exchangeCode(ctx context.Context, meta *ASMetadata, serverID, upstreamURL, clientID, redirectURI, code, verifier string) (*TokenRecord, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	}
	if meta.Resource != "" {
		form.Set("resource", meta.Resource)
	}
	tr, err := m.postTokenForm(ctx, meta.TokenEndpoint, form)
	if err != nil {
		return nil, err
	}
	rec := &TokenRecord{
		ServerID:      serverID,
		UpstreamURL:   upstreamURL,
		AccessToken:   tr.AccessToken,
		RefreshToken:  tr.RefreshToken,
		TokenType:     tr.TokenType,
		Scope:         tr.Scope,
		ExpiresAt:     tr.expiry(),
		Issuer:        meta.Issuer,
		TokenEndpoint: meta.TokenEndpoint,
		ClientID:      clientID,
		RedirectURI:   redirectURI,
	}
	return rec, nil
}

// GetValidToken returns a valid bearer token for (serverID, upstreamURL), performing
// a singleflight refresh-token exchange when expired or when refused matches the stored token.
// A caller whose older token was rejected after another request already renewed gets the newer
// token without starting another renewal.
func (m *Manager) GetValidToken(ctx context.Context, serverID, upstreamURL, refused string) (string, error) {
	rec, ok := m.Store.Get(serverID, upstreamURL)
	if !ok || rec.AccessToken == "" {
		return "", ErrAuthRequired
	}
	force := refused != "" && rec.AccessToken == refused
	if !force && !rec.IsExpired(90*time.Second) {
		return rec.AccessToken, nil
	}
	if rec.RefreshToken == "" || rec.TokenEndpoint == "" || rec.ClientID == "" {
		if !force && !rec.IsExpired(0) {
			return rec.AccessToken, nil
		}
		return "", ErrAuthRequired
	}

	// Singleflight refresh per sign-in so concurrent agent sessions never race refresh rotation. A
	// request for a new sign-in does not wait for the one before it.
	flight := serverID + "\x00" + rec.RefreshToken
	m.mu.Lock()
	if existing, inFlight := m.refreshFlight[flight]; inFlight {
		m.mu.Unlock()
		select {
		case <-existing.done:
			return existing.token, existing.err
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	call := &refreshCall{done: make(chan struct{})}
	m.refreshFlight[flight] = call
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.refreshFlight, flight)
		m.mu.Unlock()
		close(call.done)
	}()
	call.token, call.err = m.refresh(ctx, rec)
	return call.token, call.err
}

// refresh exchanges the refresh token of rec for new tokens and stores them. Its answer belongs to
// this sign-in only: when the vault holds another one or none by then, that stays as it is.
func (m *Manager) refresh(ctx context.Context, rec TokenRecord) (string, error) {
	sent := rec.RefreshToken
	if now, ok := m.Store.Get(rec.ServerID, rec.UpstreamURL); ok && now.AccessToken != rec.AccessToken {
		// It changed since the caller looked, and many servers accept a refresh token only once.
		return now.AccessToken, nil
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {sent},
		"client_id":     {rec.ClientID},
	}
	tr, err := m.postTokenForm(ctx, rec.TokenEndpoint, form)
	if err != nil {
		if now, ok := m.Store.Get(rec.ServerID, rec.UpstreamURL); !ok || now.RefreshToken != sent {
			return "", ErrAccountChanged
		}
		return "", fmt.Errorf("refresh token failed (%w): %v", ErrAuthRequired, err)
	}
	rec.AccessToken, rec.ExpiresAt = tr.AccessToken, tr.expiry()
	if tr.RefreshToken != "" {
		rec.RefreshToken = tr.RefreshToken
	}
	if tr.TokenType != "" {
		rec.TokenType = tr.TokenType
	}
	if tr.Scope != "" {
		rec.Scope = tr.Scope
	}
	if err := m.Store.replace(sent, rec); err != nil {
		return "", err
	}
	return rec.AccessToken, nil
}

// HasValidOrRefreshableToken reports whether the server has stored tokens.
func (m *Manager) HasValidOrRefreshableToken(serverID, upstreamURL string) (authenticated bool, expiresAt *time.Time) {
	rec, ok := m.Store.Get(serverID, upstreamURL)
	if !ok || rec.AccessToken == "" {
		return false, nil
	}
	if !rec.ExpiresAt.IsZero() {
		t := rec.ExpiresAt
		expiresAt = &t
	}
	if rec.IsExpired(0) && rec.RefreshToken == "" {
		return false, expiresAt
	}
	return true, expiresAt
}

// Logout cancels any pending login flow and removes stored tokens, in this order. So nothing comes back that a login saves at
// this moment.
func (m *Manager) Logout(serverID, upstreamURL string) error {
	m.endLogins(serverID, signedOut)
	return m.Store.Delete(serverID, upstreamURL)
}

// postTokenForm asks a token server for tokens. A server can repeat what it got, so the error does
// not show the keys of the form.
func (m *Manager) postTokenForm(ctx context.Context, endpoint string, form url.Values) (*tokenResponse, error) {
	tr, err := m.sendTokenForm(ctx, endpoint, form)
	if err != nil {
		return nil, errors.New(failure.Hide(err.Error(), form.Get("refresh_token"), form.Get("code"), form.Get("code_verifier")))
	}
	return tr, nil
}

func (m *Manager) sendTokenForm(ctx context.Context, endpoint string, form url.Values) (*tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := m.send(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, cut := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("token endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var tr tokenResponse
	var odd *json.UnmarshalTypeError // such as a list of scopes, which does not matter while the tokens are there
	if err := json.Unmarshal(raw, &tr); err != nil && !errors.As(err, &odd) {
		if cut != nil { // which says nothing about the sign-in
			return nil, fmt.Errorf("reading the token response: %w", cut)
		}
		return nil, fmt.Errorf("parse token response: %w", err)
	}
	if tr.OK != nil && !*tr.OK {
		msg := tr.Error
		if tr.ErrorDescription != "" {
			msg += ": " + tr.ErrorDescription
		}
		if msg == "" {
			msg = "upstream returned ok=false"
		}
		return nil, fmt.Errorf("token endpoint error: %s", msg)
	}
	if tr.AccessToken == "" && tr.AuthedUser != nil && tr.AuthedUser.AccessToken != "" {
		tr.AccessToken = tr.AuthedUser.AccessToken
		if tr.RefreshToken == "" {
			tr.RefreshToken = tr.AuthedUser.RefreshToken
		}
		if tr.TokenType == "" {
			tr.TokenType = tr.AuthedUser.TokenType
		}
		if tr.ExpiresIn == 0 {
			tr.ExpiresIn = tr.AuthedUser.ExpiresIn
		}
		if tr.Scope == "" {
			tr.Scope = tr.AuthedUser.Scope
		}
	}
	if tr.AccessToken == "" {
		if tr.Error != "" {
			return nil, fmt.Errorf("token endpoint error: %s (%s)", tr.Error, tr.ErrorDescription)
		}
		return nil, errors.New("token endpoint response missing access_token")
	}
	return &tr, nil
}

func generatePKCE() (verifier, challenge string, err error) {
	verifier, err = randomURLSafe(32)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func randomURLSafe(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// OpenBrowser opens a page in the default browser of this computer.
func OpenBrowser(rawURL string) error {
	// The programs below also open files, and links that start other programs.
	if u, err := url.Parse(rawURL); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("%s is not a web address", rawURL)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", rawURL)
	case "linux":
		cmd = exec.Command("xdg-open", rawURL)
	default:
		return fmt.Errorf("unsupported OS %s for auto-opening browser", runtime.GOOS)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}
