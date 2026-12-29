package manifest

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const VaultedHeaderPrefix = "secret:/mcpscope/headers/"

// BeforeKeyRef names the copy of BeforeKey in the key store. Version 0.3 drops that from the settings each time it saves them,
// because it does not know it, but it keeps every record of the key store. No header has a name with a dot.
func BeforeKeyRef(server string) string { return VaultedHeaderPrefix + server + "/before.key" }

// Existing files keep version 1 until their first Global switch. Older helpers
// must reject a file with Global grants instead of silently dropping them.
const SchemaVersion = 2

// InitialSchema keeps an ordinary per-project setup readable by pre-Global builds.
const InitialSchema = 1

// ErrNewer says that a newer MCPScope wrote the settings. They are not damaged, so nobody has to
// repair them or start over: this version only does not know everything that is in them.
var ErrNewer = errors.New("these settings are from a newer MCPScope. Open the newer one again, or update this one")

var (
	sensitiveKey    = regexp.MustCompile(`(?i)(?:^|[-_])(?:authorization|cookie|token|password|passwd|secret|key|auth|credential|session|sig|signature)$`)
	validHeaderName = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	validIDRe       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

	forbiddenUpstreamHeaders = map[string]bool{
		"host":                 true,
		"content-length":       true,
		"transfer-encoding":    true,
		"connection":           true,
		"keep-alive":           true,
		"proxy-connection":     true,
		"proxy-authorization":  true,
		"te":                   true,
		"trailer":              true,
		"upgrade":              true,
		"content-type":         true,
		"accept":               true,
		"mcp-session-id":       true,
		"mcp-protocol-version": true,
	}

	// Hardcoded machine home path guard for git-tracked manifest portability.
	absHomePathRe = regexp.MustCompile(`(?:/Users/[^/\s"']+|/home/[^/\s"']+|[A-Za-z]:\\Users\\[^\\\s"']+)`)

	// Hard credential detectors — NEVER exempted even if adjacent to a reference.
	hardSecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
		regexp.MustCompile(`\bsk-(?:live|test|proj|ant)-[A-Za-z0-9_-]{12,}\b`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{12,}`),
	}

	// Embedded credentials in any URL scheme, e.g. postgres://user:rawpass@host.
	// Checked separately so safe template placeholders like postgresql://app:{password}@host are allowed.
	urlUserinfoRe = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://([^/\s"'@:]+):([^/\s"'@]+)@`)
	templateVarRe = regexp.MustCompile(`^(?:\{[A-Za-z_][A-Za-z0-9_]*\}|\$\{[A-Za-z_][A-Za-z0-9_]*\}|<[A-Za-z_][A-Za-z0-9_-]*>)$`)

	// Key-value secret assignment detector (handles both unquoted TOML/env and quoted JSON keys, preserving ${VAR}).
	kvSecretRe = regexp.MustCompile(`(?i)\b(password|passwd|secret|api[_-]?key|access[_-]?token|auth[_-]?token|private[_-]?key|authorization)"?\s*([:=])\s*["']?(\$\{[A-Za-z_][A-Za-z0-9_]*\}|[^\s"',}\]]+)`)

	// Validated safe secret-store reference URIs & env placeholders (NEVER raw credentials).
	// Rejects traversal segments (.., .), whitespace, +, =, ?, #, and appended trailing tokens.
	safeSecretRefWholeRe = regexp.MustCompile(`^(?:secret:/{1,2}[A-Za-z0-9_~-]+(?:/[A-Za-z0-9_~.-]+)*|(?:op|vault|keychain|aws-sm|gcp-sm|1p)://[A-Za-z0-9_~-]+(?:/[A-Za-z0-9_~.-]+)*|\$\{[A-Za-z_][A-Za-z0-9_]*\})$`)
	safeSecretRefFindRe  = regexp.MustCompile(`\b(?:secret:/{1,2}[A-Za-z0-9_~-]+(?:/[A-Za-z0-9_~.-]+)*|(?:op|vault|keychain|aws-sm|gcp-sm|1p)://[A-Za-z0-9_~-]+(?:/[A-Za-z0-9_~.-]+)*)|\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
	// Agents also know ${NAME:-default}, ${env:NAME}, {env:NAME} and {file:path}.
	placeholderRe = regexp.MustCompile(`\$\{[A-Za-z_][^{}\s]*\}|\{(?:env|file|input|command):[^{}]+\}`)
	nextRefRe     = regexp.MustCompile(`^\s+\$\{[A-Za-z_][A-Za-z0-9_]*\}`)

	safePlaceholderValues = map[string]bool{
		"":           true,
		"null":       true,
		"true":       true,
		"false":      true,
		"none":       true,
		"redacted":   true,
		"[redacted]": true,
	}

	loopbackHosts = map[string]bool{
		"127.0.0.1": true,
		"localhost": true,
		"::1":       true,
	}

	validVendors = map[string]bool{
		"claude":   true,
		"codex":    true,
		"agy":      true,
		"opencode": true,
	}
)

// Manifest is the zero-secret, $HOME-relative declarative source of truth.
type Manifest struct {
	SchemaVersion int                     `json:"schema_version"`
	Broker        BrokerConfig            `json:"broker"`
	Cache         CacheConfig             `json:"cache,omitempty"`
	Servers       map[string]ServerConfig `json:"servers"`
	Repos         map[string]RepoConfig   `json:"repos"`
	Global        GlobalConfig            `json:"global,omitzero"`
}

// BrokerConfig points to the built-in standalone `mcpscope serve` daemon.
type BrokerConfig struct {
	BaseURL                string `json:"base_url"`
	SocketPath             string `json:"socket_path,omitempty"`
	APIKeyEnv              string `json:"api_key_env,omitempty"`
	LocalTokenFile         string `json:"local_token_file,omitempty"`
	AllowLegacyGlobalRoute bool   `json:"allow_legacy_global_route,omitempty"`
}

// CacheConfig configures MCPScope's RAM-only two-tier response cache.
type CacheConfig struct {
	Tier1TTLSec   int  `json:"tier1_ttl_sec,omitempty"`   // default 300s (tools/list, resources/list, prompts/list)
	Tier2ReadOnly bool `json:"tier2_read_only,omitempty"` // opt-in serving for readOnlyHint tools/call
	Tier2TTLSec   int  `json:"tier2_ttl_sec,omitempty"`   // default 60s
	MaxEntries    int  `json:"max_entries,omitempty"`     // default 512
}

// OAuthConfig holds optional pre-registered public OAuth 2.1 PKCE client settings
// for remote MCP servers that do not support RFC 7591 Dynamic Client Registration (e.g. Slack).
// Never stores client secrets — public client_id + loopback callback port only.
type OAuthConfig struct {
	ClientID     string   `json:"client_id,omitempty"`
	CallbackPort int      `json:"callback_port,omitempty"`
	CallbackPath string   `json:"callback_path,omitempty"` // default "/callback" when callback_port > 0
	Scopes       []string `json:"scopes,omitempty"`
}

// AuthSettings say how a server knows its user. ServerConfig.BeforeKey keeps the ones that a stored
// key replaced, so that the server can go back to them without that key.
type AuthSettings struct {
	AuthTier string            `json:"auth_tier,omitempty"`
	OAuth    *OAuthConfig      `json:"oauth,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
}

// ServerConfig describes one logical MCP server.
// Remote HTTP servers route through MCPScope's built-in daemon (/mcp/s/<broker_id>)
// so OAuth sign-in happens ONCE per account across all vendors. Local stdio servers
// run directly under each agent client (never trapped in launchd).
type ServerConfig struct {
	StdioMode        string            `json:"stdio_mode,omitempty"`
	AllowDaemonStdio bool              `json:"allow_daemon_stdio,omitempty"`
	Transport        string            `json:"transport"` // "http" | "stdio"
	URL              string            `json:"url,omitempty"`
	BrokerID         string            `json:"broker_id,omitempty"`  // defaults to server map key for daemon proxies
	AuthTier         string            `json:"auth_tier,omitempty"`  // "broker" | "vaulted_header" | "vendor_managed" | "byo" | "none"
	Account          string            `json:"account,omitempty"`    // human label, e.g. "work"
	OAuth            *OAuthConfig      `json:"oauth,omitempty"`      // optional static public PKCE client (for non-DCR servers like Slack)
	CacheMode        string            `json:"cache_mode,omitempty"` // "" (inherit) | "read_only" | "off"
	Command          string            `json:"command,omitempty"`
	Args             []string          `json:"args,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	BeforeKey        *AuthSettings     `json:"before_key,omitempty"` // set and removed by `mcpscope vault`
	Env              map[string]string `json:"env,omitempty"`
	StartupTimeout   int               `json:"startup_timeout_sec,omitempty"`
	AccessContract   string            `json:"access_contract,omitempty"` // "read_only" | "read_write" | "browser_control"
	Vendors          []string          `json:"vendors,omitempty"`         // empty => all repo vendors
	Notes            string            `json:"notes,omitempty"`
}

const GatewayServerName = "mcpscope"

// RepoConfig declares per-repository MCP grants.
type RepoConfig struct {
	Gateway             *bool                   `json:"gateway,omitempty"`
	Path                string                  `json:"path"` // $HOME-relative path, e.g. "$HOME/dev/my-app"
	ClaudeLocalFallback bool                    `json:"claude_local_fallback,omitempty"`
	Worktrees           string                  `json:"worktrees,omitempty"` // "auto" (default) | "none"
	Vendors             []string                `json:"vendors"`             // subset of ["claude", "codex", "agy", "opencode"]
	Servers             map[string]ServerToggle `json:"servers"`
}

// ServerToggle enables or disables a catalog server for one repository.
type ServerToggle struct {
	Exposure string `json:"exposure,omitempty"`
	Enabled  bool   `json:"enabled"`
}

func (t ServerToggle) EffectiveExposure() string {
	if t.Exposure == "" {
		return "native"
	}
	return t.Exposure
}

func (r RepoConfig) GatewayEnabled() bool {
	return len(r.Vendors) > 0 && (r.Gateway == nil || *r.Gateway)
}

// DefaultBroker returns the standard local standalone `mcpscope serve` configuration.
func DefaultBroker() BrokerConfig {
	return BrokerConfig{
		BaseURL:    "http://127.0.0.1:8787",
		SocketPath: "$HOME/.mcpscope/run/mcpscope.sock",
	}
}

func DefaultHomeDir() string {
	if v := os.Getenv("MCPSCOPE_HOME"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mcpscope")
}
func DefaultStateDir() string {
	if v := os.Getenv("MCPSCOPE_STATE_DIR"); v != "" {
		return v
	}
	return DefaultHomeDir()
}
func DefaultManifestPath() string {
	if v := os.Getenv("MCPSCOPE_MANIFEST"); v != "" {
		return v
	}
	return filepath.Join(DefaultHomeDir(), "manifest.json")
}

var datedCopy = regexp.MustCompile(`^([0-9]{8}-[0-9]{6})(?:-([0-9]+))?$`)

// DamagedCopy finds the last settings file kept by a start over. Older versions could
// stop after moving the file away, before the new one was in place.
func DamagedCopy(path string) string {
	dir, base := filepath.Split(path)
	files, _ := os.ReadDir(filepath.Dir(path))
	var latest, copyPath string
	var number int
	for _, file := range files {
		suffix, ok := strings.CutPrefix(file.Name(), base+".")
		if !ok || !file.Type().IsRegular() {
			continue
		}
		m := datedCopy.FindStringSubmatch(suffix)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		if m[1] > latest || m[1] == latest && n > number {
			latest, number, copyPath = m[1], n, filepath.Join(dir, file.Name())
		}
	}
	return copyPath
}

func LegacyManifestPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "mcpscope", "manifest.json")
}
func LegacyStateDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "mcpscope")
}
func LegacyHomePending(path string) bool {
	canonical := filepath.Join(DefaultHomeDir(), "manifest.json")
	if filepath.Clean(path) != filepath.Clean(canonical) {
		return false
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		return false
	}
	for _, p := range []string{LegacyManifestPath(), filepath.Join(LegacyStateDir(), "tokens.enc")} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func VaultDir(state string) string    { return filepath.Join(state, "vault") }
func RunDir(state string) string      { return filepath.Join(state, "run") }
func SocketPath(state string) string  { return filepath.Join(RunDir(state), "mcpscope.sock") }
func ReceiptsDir(state string) string { return filepath.Join(state, "state", "receipts") }
func BackupsDir(state string) string  { return filepath.Join(state, "backups") }
func LogsDir(state string) string     { return filepath.Join(state, "logs") }

// PrivateDir makes one of these folders. They hold the access token, the sign-ins with their key and the backups, and the
// home folder of MCPScope can be in a repository: people link it, or manifest.json alone, into the one with their
// dotfiles. So a .gitignore hides everything in it, and also itself. The home folder gets none, because the settings
// may be shared.
func PrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	rules := filepath.Join(dir, ".gitignore")
	if _, err := os.Lstat(rules); errors.Is(err, os.ErrNotExist) {
		_ = os.WriteFile(rules, []byte("*\n"), 0o600) // the folder does its work without it
	}
	return nil
}

// HidePrivate does the same for the folders that an earlier version made.
func HidePrivate(state string) {
	for _, dir := range []string{VaultDir(state), RunDir(state), filepath.Dir(ReceiptsDir(state)), BackupsDir(state), LogsDir(state)} {
		if _, err := os.Stat(dir); err == nil {
			_ = PrivateDir(dir)
		}
	}
}

// KeepPrivate closes the folders of MCPScope for everybody but their owner, also those that were there before with
// other rights. A folder behind a link belongs to the person, and so does the home folder: they stay as they are.
func KeepPrivate(stateDir string) {
	dir, err := filepath.Abs(stateDir)
	if err != nil || dir == filepath.Dir(dir) {
		return
	}
	home, _ := os.UserHomeDir()
	checkDir, checkHome := dir, home
	if real, e := filepath.EvalSymlinks(filepath.Dir(dir)); e == nil {
		checkDir = filepath.Join(real, filepath.Base(dir))
	}
	if real, e := filepath.EvalSymlinks(home); e == nil {
		checkHome = real
	}
	if to, e := filepath.Rel(checkDir, checkHome); checkHome != "" && e == nil && !strings.HasPrefix(to, "..") {
		return
	}
	for _, path := range []string{dir, VaultDir(dir), RunDir(dir), filepath.Join(dir, "state"), BackupsDir(dir), LogsDir(dir)} {
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() {
			if path == dir {
				return
			}
			continue
		}
		if mode := fi.Mode().Perm(); mode&0o077 != 0 {
			_ = os.Chmod(path, mode&^0o077) // it works also when this fails, as in the sandbox of an agent
		}
	}
}

func LocalTokenPath(stateDir string) string { return filepath.Join(RunDir(stateDir), "local.token") }

func tokenPath(stateDir, explicitPath string) (string, error) {
	if explicitPath != "" {
		return ExpandHome(explicitPath)
	}
	return LocalTokenPath(stateDir), nil
}

// ReadLocalToken does not create files during dry runs and verification.
func ReadLocalToken(stateDir, explicitPath string) (string, error) {
	path, err := tokenPath(stateDir, explicitPath)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", errors.New("local token must be a regular file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return "", errors.New("invalid local token")
	}
	return token, nil
}

// EnsureLocalToken returns the local token, and makes one when there is none.
func EnsureLocalToken(stateDir, explicitPath string) (string, error) {
	if explicitPath == "" {
		KeepPrivate(stateDir)
	}
	var b [32]byte
	rand.Read(b[:])
	return keepLocalToken(stateDir, explicitPath, hex.EncodeToString(b[:]), true)
}

// KeepLocalToken publishes this token as a fully written file when there is none. It never replaces
// the token of somebody else, and returns the one that counts. It does not make the folder again: somebody
// can remove that at any moment, and it must not come back by itself.
func KeepLocalToken(stateDir, explicitPath, token string) (string, error) {
	return keepLocalToken(stateDir, explicitPath, token, false)
}

func keepLocalToken(stateDir, explicitPath, token string, makeFolder bool) (string, error) {
	path, err := tokenPath(stateDir, explicitPath)
	if err != nil {
		return "", err
	}
	found, err := ReadLocalToken(stateDir, explicitPath)
	if err == nil {
		if fi, e := os.Stat(path); e != nil {
			return "", e
		} else if fi.Mode().Perm() != 0600 {
			err = os.Chmod(path, 0600)
		}
		return found, err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	dir := filepath.Dir(path)
	if makeFolder {
		private := PrivateDir
		if explicitPath != "" { // that can be a folder with other files
			private = func(dir string) error { return os.MkdirAll(dir, 0o700) }
		}
		if err = private(dir); err != nil {
			return "", err
		}
	}
	tmp, err := os.CreateTemp(dir, ".local-token-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(token)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	if err = os.Link(tmp.Name(), path); errors.Is(err, os.ErrExist) {
		return ReadLocalToken(stateDir, explicitPath)
	}
	return token, err
}

// Load reads and strictly validates a manifest file.
func Load(path string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", path, err)
	}
	var file struct {
		SchemaVersion int `json:"schema_version"`
	}
	if json.Unmarshal(raw, &file) == nil && file.SchemaVersion > SchemaVersion {
		return nil, fmt.Errorf("manifest %s: %w", path, ErrNewer)
	}
	if err := CheckNoSecrets(string(raw)); err != nil {
		return nil, fmt.Errorf("manifest %s rejected: %w", path, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	if m.Broker.BaseURL == "" {
		m.Broker.BaseURL = DefaultBroker().BaseURL
	}
	if m.Servers == nil {
		m.Servers = map[string]ServerConfig{}
	}
	if m.Repos == nil {
		m.Repos = map[string]RepoConfig{}
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("validate manifest %s: %w", path, err)
	}
	return &m, nil
}

// The patience of a writer that finds the manifest locked. They are variables for the test.
var (
	lockNotice = 2 * time.Second
	lockLimit  = 20 * time.Second
)

// WithLock serializes cross-process read-modify-write manifest mutations via an advisory flock.
// It waits for another writer, but not for good.
func WithLock(path string, fn func() error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create manifest lock dir %s: %w", dir, err)
	}
	if dir == filepath.Clean(DefaultHomeDir()) { // the settings can also be in a folder of the person
		KeepPrivate(dir)
		KeepPrivate(DefaultStateDir())
	}
	f, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open manifest lock: %w", err)
	}
	defer f.Close()
	if err := waitForLock(int(f.Fd())); err != nil {
		return err
	}
	defer func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }()
	return fn()
}

// Locked reports whether somebody changes the settings right now. It does not wait for them.
func Locked(path string) bool {
	f, err := os.Open(path + ".lock")
	if err != nil {
		return false
	}
	defer f.Close() // that also lets go of the lock
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

// waitForLock says when it takes long. A command that stands still without a word looks broken,
// and one writer that hangs must not block all others with it.
func waitForLock(fd int) error {
	start, told := time.Now(), false
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return fmt.Errorf("lock manifest: %w", err)
		}
		waited := time.Since(start)
		if waited > lockLimit {
			return fmt.Errorf("another mcpscope command still changes the settings after %s, so nothing was changed here. Try again when it is done, or stop it when it hangs", lockLimit)
		}
		if waited > lockNotice && !told {
			told = true
			fmt.Fprintln(os.Stderr, "Another mcpscope command changes the settings. Waiting for it.")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// Save atomically writes a validated manifest file (0600 temp -> sync -> rename).
func Save(path string, m *Manifest) error {
	if err := m.Validate(); err != nil {
		return fmt.Errorf("refusing to save invalid manifest: %w", err)
	}
	encoded, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(knownBefore(string(encoded)), '\n')
	if err := CheckNoSecrets(string(encoded)); err != nil {
		return fmt.Errorf("refusing to write manifest containing secret pattern: %w", err)
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // the settings can be a link into a folder that the user keeps in Git, and it stays one
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	tmpName = ""
	return nil
}

// Validate enforces all fail-closed manifest invariants. The same manifest always gives the
// same text, because the daemon compares it to see if anything changed. So the checks that
// look for a second server or header go in sorted order.
func (m *Manifest) Validate() error {
	var errs []string
	if m.SchemaVersion != InitialSchema && m.SchemaVersion != SchemaVersion {
		errs = append(errs, fmt.Sprintf("schema_version must be 1 or %d, got %d", SchemaVersion, m.SchemaVersion))
	}
	errs = append(errs, m.globalErrors()...)
	if err := ValidateURL(m.Broker.BaseURL, true); err != nil {
		errs = append(errs, fmt.Sprintf("broker.base_url: %v", err))
	}
	if m.Broker.SocketPath != "" && absHomePathRe.MatchString(m.Broker.SocketPath) {
		errs = append(errs, "broker.socket_path must use $HOME instead of an absolute user home path")
	}
	if m.Broker.LocalTokenFile != "" && absHomePathRe.MatchString(m.Broker.LocalTokenFile) {
		errs = append(errs, "broker.local_token_file must use $HOME instead of an absolute user home path")
	}

	brokerIDs := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
		srv := m.Servers[name]
		if name == GatewayServerName || srv.EffectiveBrokerID(name) == GatewayServerName {
			errs = append(errs, fmt.Sprintf("servers.%s: %q is reserved for the gateway (name and broker ID)", name, GatewayServerName))
		}
		if srv.UsesDaemonProxy() || srv.Transport == "stdio" {
			id := srv.EffectiveBrokerID(name)
			if !validIDRe.MatchString(id) {
				errs = append(errs, fmt.Sprintf("servers.%s: invalid broker id", name))
			}
			if other, ok := brokerIDs[id]; ok {
				errs = append(errs, fmt.Sprintf("servers.%s and %s share broker id %q", name, other, id))
			}
			brokerIDs[id] = name
		}
		if !validIDRe.MatchString(name) {
			errs = append(errs, fmt.Sprintf("servers.%s: invalid identifier", name))
		}
		if srv.CacheMode != "" && srv.CacheMode != "default" && srv.CacheMode != "read_only" && srv.CacheMode != "off" {
			errs = append(errs, fmt.Sprintf("servers.%s.cache_mode: invalid value %q", name, srv.CacheMode))
		}
		if srv.Headers != nil && srv.Transport != "http" {
			errs = append(errs, fmt.Sprintf("servers.%s: headers require http", name))
		}
		seenHeaders := map[string]bool{}
		vaulted := false
		for _, k := range slices.Sorted(maps.Keys(srv.Headers)) {
			v := srv.Headers[k]
			key := strings.ToLower(k)
			if !validHeaderName.MatchString(k) || IsForbiddenUpstreamHeader(k) || seenHeaders[key] || strings.ContainsAny(v, "\r\n") ||
				absHomePathRe.MatchString(v) || CheckNoSecrets(k) != nil || CheckNoSecretsKeyValue(k, v) != nil {
				errs = append(errs, fmt.Sprintf("servers.%s: invalid, duplicate, forbidden or unsafe header", name))
			}
			seenHeaders[key] = true
			if strings.HasPrefix(v, VaultedHeaderPrefix) {
				if srv.EffectiveAuthTier() != "vaulted_header" {
					errs = append(errs, fmt.Sprintf("servers.%s: vaulted header reference requires auth_tier=vaulted_header", name))
				}
				if !IsSafeSecretRef(v) || strings.TrimSpace(v) != v {
					errs = append(errs, fmt.Sprintf("servers.%s: invalid vaulted header reference", name))
				}
				vaulted = true
			} else if srv.UsesDaemonProxy() && IsSafeSecretRef(v) && !(strings.HasPrefix(v, "${") && strings.HasSuffix(v, "}")) {
				errs = append(errs, fmt.Sprintf("servers.%s: unsupported secret reference scheme in daemon-proxied header %q", name, k))
			}
		}
		if srv.EffectiveAuthTier() == "vaulted_header" && (!vaulted || srv.OAuth != nil || srv.Transport != "http") {
			errs = append(errs, fmt.Sprintf("servers.%s: vaulted_header requires http, a vaulted header reference and no OAuth", name))
		}
		switch srv.Transport {
		case "http":
			if srv.StdioMode != "" || srv.AllowDaemonStdio {
				errs = append(errs, fmt.Sprintf("servers.%s: stdio_mode and allow_daemon_stdio require stdio", name))
			}
			if srv.Command != "" || len(srv.Args) > 0 {
				errs = append(errs, fmt.Sprintf("servers.%s: http server must not specify command/args", name))
			}
			if err := ValidateURL(srv.URL, false); err != nil {
				errs = append(errs, fmt.Sprintf("servers.%s.url: %v", name, err))
			}
			tier := srv.EffectiveAuthTier()
			if tier != "broker" && tier != "vaulted_header" && tier != "vendor_managed" && tier != "byo" && tier != "none" {
				errs = append(errs, fmt.Sprintf("servers.%s.auth_tier: invalid value %q", name, tier))
			}
			if srv.OAuth != nil {
				if srv.OAuth.CallbackPort < 0 || srv.OAuth.CallbackPort > 65535 {
					errs = append(errs, fmt.Sprintf("servers.%s.oauth.callback_port: out of range (%d)", name, srv.OAuth.CallbackPort))
				}
				if srv.OAuth.CallbackPath != "" && !strings.HasPrefix(srv.OAuth.CallbackPath, "/") {
					errs = append(errs, fmt.Sprintf("servers.%s.oauth.callback_path: must start with '/'", name))
				}
				if err := CheckNoSecrets(srv.OAuth.ClientID); err != nil {
					errs = append(errs, fmt.Sprintf("servers.%s.oauth.client_id: %v", name, err))
				}
			}
		case "stdio":
			switch srv.EffectiveStdioMode() {
			case "shim", "direct":
			case "daemon_managed":
				if !srv.AllowDaemonStdio {
					errs = append(errs, fmt.Sprintf("servers.%s: daemon_managed requires allow_daemon_stdio: true", name))
				}
			default:
				errs = append(errs, fmt.Sprintf("servers.%s: invalid stdio_mode %q", name, srv.StdioMode))
			}
			if srv.URL != "" {
				errs = append(errs, fmt.Sprintf("servers.%s: stdio server must not specify url", name))
			}
			if strings.TrimSpace(srv.Command) == "" {
				errs = append(errs, fmt.Sprintf("servers.%s: stdio server requires command", name))
			}
			if absHomePathRe.MatchString(srv.Command) {
				errs = append(errs, fmt.Sprintf("servers.%s.command: use $HOME instead of hardcoded home path", name))
			}
			if err := CheckNoSecrets(srv.Command); err != nil {
				errs = append(errs, fmt.Sprintf("servers.%s.command: %v", name, err))
			}
			for i, a := range srv.Args {
				if absHomePathRe.MatchString(a) {
					errs = append(errs, fmt.Sprintf("servers.%s.args[%d]: use $HOME instead of hardcoded home path", name, i))
				}
				if err := CheckNoSecrets(a); err != nil {
					errs = append(errs, fmt.Sprintf("servers.%s.args[%d]: %v", name, i, err))
				}
			}
			for k, v := range srv.Env {
				if absHomePathRe.MatchString(v) {
					errs = append(errs, fmt.Sprintf("servers.%s.env.%s: use $HOME instead of hardcoded home path", name, k))
				}
				if err := CheckNoSecretsKeyValue(k, v); err != nil {
					errs = append(errs, fmt.Sprintf("servers.%s.env.%s: %v", name, k, err))
				}
			}
		default:
			errs = append(errs, fmt.Sprintf("servers.%s.transport: must be \"http\" or \"stdio\", got %q", name, srv.Transport))
		}
		for _, v := range srv.Vendors {
			if !validVendors[v] {
				errs = append(errs, fmt.Sprintf("servers.%s.vendors: unsupported vendor %q", name, v))
			}
		}
	}

	for slug, repo := range m.Repos {
		if !validIDRe.MatchString(slug) {
			errs = append(errs, fmt.Sprintf("repos.%s: invalid slug", slug))
		}
		if strings.TrimSpace(repo.Path) == "" {
			errs = append(errs, fmt.Sprintf("repos.%s.path: required", slug))
		} else if absHomePathRe.MatchString(repo.Path) {
			errs = append(errs, fmt.Sprintf("repos.%s.path: must use $HOME instead of hardcoded user home path", slug))
		}
		if repo.Worktrees != "" && repo.Worktrees != "auto" && repo.Worktrees != "none" {
			errs = append(errs, fmt.Sprintf("repos.%s.worktrees: must be auto or none", slug))
		}
		for _, v := range repo.Vendors {
			if !validVendors[v] {
				errs = append(errs, fmt.Sprintf("repos.%s.vendors: unsupported vendor %q", slug, v))
			}
		}
		for srvName, t := range repo.Servers {
			srv, ok := m.Servers[srvName]
			switch t.EffectiveExposure() {
			case "native":
			case "gateway":
				if ok && srv.Transport == "stdio" {
					if !srv.AllowDaemonStdio {
						errs = append(errs, fmt.Sprintf("repos.%s.servers.%s: gateway exposure for stdio server requires allow_daemon_stdio: true", slug, srvName))
					}
				} else if ok && !srv.UsesDaemonProxy() {
					errs = append(errs, fmt.Sprintf("repos.%s.servers.%s: gateway exposure requires brokered HTTP", slug, srvName))
				}
				if ok && len(srv.Vendors) > 0 {
					for _, rv := range repo.Vendors {
						if !srv.AllowsVendor(rv) {
							errs = append(errs, fmt.Sprintf("repos.%s.servers.%s: gateway exposure cannot be used when server vendors exclude repo vendor %q", slug, srvName, rv))
						}
					}
				}
			default:
				errs = append(errs, fmt.Sprintf("repos.%s.servers.%s: invalid exposure %q", slug, srvName, t.Exposure))
			}
			if !ok {
				errs = append(errs, fmt.Sprintf("repos.%s.servers.%s: unknown server in catalog", slug, srvName))
			}
		}
	}

	if len(errs) > 0 {
		sort.Strings(errs)
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (s ServerConfig) EffectiveStdioMode() string {
	if s.Transport != "stdio" {
		return ""
	}
	if s.StdioMode == "" {
		return "shim"
	}
	return s.StdioMode
}

func (s ServerConfig) UsesDaemonStdio() bool {
	return s.Transport == "stdio" && s.AllowDaemonStdio && s.EffectiveStdioMode() == "daemon_managed"
}

func (s ServerConfig) UsesDaemonProxy() bool {
	return s.Transport == "http" && (s.EffectiveAuthTier() == "broker" || s.EffectiveAuthTier() == "vaulted_header")
}

// EffectiveAuthTier defaults http servers to "broker" and stdio servers to "none".
func (s ServerConfig) EffectiveAuthTier() string {
	if s.AuthTier != "" {
		return s.AuthTier
	}
	if s.Transport == "http" {
		return "broker"
	}
	return "none"
}

// EffectiveBrokerID returns the daemon upstream server name for /mcp/s/<id>.
func (s ServerConfig) EffectiveBrokerID(name string) string {
	if s.BrokerID != "" {
		return s.BrokerID
	}
	return name
}

// AllowsVendor reports whether the server is enabled for the given vendor.
func (s ServerConfig) AllowsVendor(vendor string) bool {
	if len(s.Vendors) == 0 {
		return true
	}
	for _, v := range s.Vendors {
		if v == vendor {
			return true
		}
	}
	return false
}

// BrokerEndpointURL builds the per-server daemon URL (/mcp/s/<id>).
func (m *Manifest) BrokerEndpointURL(serverName string, srv ServerConfig) string {
	base := strings.TrimRight(m.Broker.BaseURL, "/")
	return fmt.Sprintf("%s/mcp/s/%s", base, url.PathEscape(srv.EffectiveBrokerID(serverName)))
}

func (m *Manifest) BrokerRepoEndpointURL(repoSlug, serverName string, srv ServerConfig) string {
	return fmt.Sprintf("%s/mcp/r/%s/s/%s", strings.TrimRight(m.Broker.BaseURL, "/"), url.PathEscape(repoSlug), url.PathEscape(srv.EffectiveBrokerID(serverName)))
}

func (m *Manifest) BrokerGatewayEndpointURL(repoSlug string) string {
	return strings.TrimRight(m.Broker.BaseURL, "/") + "/mcp/r/" + url.PathEscape(repoSlug) + "/gateway"
}

func ParseGatewayPath(path string) (slug string, ok bool) {
	parts := strings.Split(path, "/")
	if len(parts) != 5 || parts[0] != "" || parts[1] != "mcp" || parts[2] != "r" || !validIDRe.MatchString(parts[3]) || parts[4] != "gateway" {
		return "", false
	}
	return parts[3], true
}

// ParseBrokerPath accepts scoped, Global and legacy endpoints. URL.Path is already unescaped.
func ParseBrokerPath(path string) (slug, id string, ok bool) {
	parts := strings.Split(path, "/")
	switch {
	case len(parts) == 4 && parts[0] == "" && parts[1] == "mcp" && parts[2] == "g":
		slug, id = GlobalScope, parts[3]
	case len(parts) == 4 && parts[0] == "" && parts[1] == "mcp" && parts[2] == "s":
		id = parts[3]
	case len(parts) == 6 && parts[0] == "" && parts[1] == "mcp" && parts[2] == "r" && validIDRe.MatchString(parts[3]) && parts[4] == "s":
		slug, id = parts[3], parts[5]
	default:
		return "", "", false
	}
	return slug, id, validIDRe.MatchString(id)
}

// IsBrokerEndpoint recognizes both scoped and legacy endpoints on this daemon.
func (m *Manifest) IsBrokerEndpoint(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", false
	}
	bu, err := url.Parse(strings.TrimSpace(m.Broker.BaseURL))
	if err != nil {
		return "", false
	}
	if !strings.EqualFold(u.Scheme, bu.Scheme) || !strings.EqualFold(u.Host, bu.Host) {
		return "", false
	}
	if _, ok := ParseGatewayPath(u.Path); ok {
		return GatewayServerName, true
	}
	_, id, ok := ParseBrokerPath(u.Path)
	return id, ok
}

// CanonicalUpstreamURL normalizes an HTTP(S) URL for collision comparison without losing query keys or path case.
func CanonicalUpstreamURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	hostPort := host
	if port != "" {
		if strings.Contains(host, ":") {
			hostPort = "[" + host + "]:" + port
		} else {
			hostPort = host + ":" + port
		}
	} else if strings.Contains(host, ":") {
		hostPort = "[" + host + "]"
	}
	path := u.Path
	if path == "" {
		path = "/"
	} else if path != "/" {
		path = strings.TrimRight(path, "/")
	}
	query := ""
	if u.RawQuery != "" {
		vals, err := url.ParseQuery(u.RawQuery)
		if err == nil {
			query = vals.Encode()
		} else {
			query = u.RawQuery
		}
	}
	out := scheme + "://" + hostPort + path
	if query != "" {
		out += "?" + query
	}
	return out, nil
}

// ExpandHome replaces a leading $HOME or ~ with the current user's home directory.
func ExpandHome(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if p == "$HOME" || p == "~" {
		return home, nil
	}
	if strings.HasPrefix(p, "$HOME/") {
		return filepath.Join(home, strings.TrimPrefix(p, "$HOME/")), nil
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, strings.TrimPrefix(p, "~/")), nil
	}
	return p, nil
}

// ContractHome converts an absolute path under the user's home directory into $HOME/...
// Non-home strings (including URLs like https://... or secret:/... URIs) are returned untouched!
func ContractHome(p string) string {
	if !filepath.IsAbs(p) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	clean := filepath.Clean(p)
	cleanHome := filepath.Clean(home)
	if clean == cleanHome {
		return "$HOME"
	}
	if strings.HasPrefix(clean, cleanHome+string(filepath.Separator)) {
		return "$HOME/" + filepath.ToSlash(strings.TrimPrefix(clean, cleanHome+string(filepath.Separator)))
	}
	return p
}

// ValidateURL enforces HTTPS for non-loopback endpoints and rejects embedded credentials.
// If loopbackOnly is true, non-loopback hosts are rejected (used for broker.base_url).
func ValidateURL(raw string, loopbackOnly bool) error {
	if strings.TrimSpace(raw) == "" {
		return errors.New("url is required")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.User != nil {
		return errors.New("embedded credentials in URL are forbidden")
	}
	host := strings.ToLower(u.Hostname())
	isLoopback := loopbackHosts[host]
	if loopbackOnly && !isLoopback {
		return fmt.Errorf("must bind strictly to loopback (127.0.0.1, localhost, or ::1), got %q", host)
	}
	switch u.Scheme {
	case "https":
		if host == "" {
			return errors.New("host is required")
		}
		return nil
	case "http":
		if !isLoopback {
			return fmt.Errorf("plaintext http:// is allowed only for exact loopback hosts, got %q", host)
		}
		return nil
	default:
		return fmt.Errorf("unsupported scheme %q (expected https or loopback http)", u.Scheme)
	}
}

// IsForbiddenUpstreamHeader reports whether an HTTP header name is a hop-by-hop,
// framing, or MCP protocol header that user server configs must never override.
func IsForbiddenUpstreamHeader(name string) bool {
	return forbiddenUpstreamHeaders[strings.ToLower(strings.TrimSpace(name))]
}

// IsSafeSecretRef reports whether s is a validated, traversal-free secret-store reference URI or env placeholder.
func IsSafeSecretRef(s string) bool {
	trimmed := strings.TrimSpace(s)
	if !safeSecretRefWholeRe.MatchString(trimmed) {
		return false
	}
	// Reject path traversal segments "." or ".." or suspicious base64/kv characters.
	if strings.Contains(trimmed, "..") || strings.Contains(trimmed, "/./") || strings.HasSuffix(trimmed, "/.") {
		return false
	}
	if strings.ContainsAny(trimmed, " \t\r\n+=?#") {
		return false
	}
	return true
}

// HasSecretRefs reports whether a text names a value that an agent gets from somewhere else: from
// its environment, from a file or from a key store.
func HasSecretRefs(raw string) bool {
	if placeholderRe.MatchString(raw) {
		return true
	}
	for _, m := range safeSecretRefFindRe.FindAllString(raw, -1) {
		if IsSafeSecretRef(m) {
			return true
		}
	}
	return false
}

// CheckNoSecrets returns an error if raw text contains a known credential or raw secret assignment.
// Validated secret-store references (secret:/..., op://..., vault://..., keychain://..., ${VAR}) are permitted.
func CheckNoSecrets(raw string) error {
	for _, re := range hardSecretPatterns {
		if re.MatchString(raw) {
			return errors.New("it holds a key or token in plain text")
		}
	}
	for _, m := range urlUserinfoRe.FindAllStringSubmatch(raw, -1) {
		if len(m) >= 3 && !templateVarRe.MatchString(m[2]) && !IsSafeSecretRef(m[2]) {
			return errors.New("it holds an address with a password in it")
		}
	}
	for _, loc := range kvSecretRe.FindAllStringSubmatchIndex(raw, -1) {
		full := raw[loc[0]:loc[1]]
		key := strings.ToLower(raw[loc[2]:loc[3]])
		sep := raw[loc[4]:loc[5]]
		val := strings.Trim(raw[loc[6]:loc[7]], `"'`)
		if namesSettings(raw, loc) { // what is in them comes next
			continue
		}
		if safePlaceholderValues[strings.ToLower(val)] {
			continue
		}
		// Exact safe secret-store URI: e.g. `secret:/acme-prod/db`
		if key == "secret" && sep == ":" && IsSafeSecretRef(full) {
			continue
		}
		// Safe secret reference on RHS: e.g. `API_KEY = "op://vault/item"` or `password=${DB_PASS}`
		if IsSafeSecretRef(val) {
			continue
		}
		// Safe placeholder like <your-key>
		if strings.HasPrefix(val, "<") && strings.HasSuffix(val, ">") {
			continue
		}
		// The reference can stand behind the scheme: `Authorization: Bearer ${TOKEN}`
		if schemeRe.ReplaceAllString(val, "") == "" && nextRefRe.MatchString(raw[loc[1]:]) {
			continue
		}
		return fmt.Errorf("the value of %q looks like a secret; write a reference such as ${NAME} instead", key)
	}
	return nil
}

// namesSettings reports whether a match of kvSecretRe is the name of a repository or a server, with its settings behind it.
func namesSettings(raw string, loc []int) bool {
	return strings.TrimSpace(raw[loc[4]:loc[6]]) == ":" && raw[loc[6]] == '{'
}

// knownBefore writes the last letter of such a name as its number. JSON says the same with it, but the versions before 0.4
// take the name for that of a key, and they refuse the whole file. Then nothing works after a way back.
func knownBefore(raw string) (text []byte) {
	at := 0
	for _, loc := range kvSecretRe.FindAllStringSubmatchIndex(raw, -1) {
		if last := loc[3] - 1; namesSettings(raw, loc) {
			text = fmt.Appendf(append(text, raw[at:last]...), `\u%04x`, raw[last])
			at = last + 1
		}
	}
	return append(text, raw[at:]...)
}

// CheckNoSecretsKeyValue validates an individual env/header key-value pair.
func CheckNoSecretsKeyValue(key, val string) error {
	if err := CheckNoSecrets(val); err != nil {
		return err
	}
	if val == "" || IsSafeSecretRef(val) || safePlaceholderValues[strings.ToLower(strings.TrimSpace(val))] {
		return nil
	}
	if sensitiveKey.MatchString(key) {
		return errors.New("its value looks like a secret; write a reference such as ${NAME} instead")
	}
	return CheckNoSecrets(key + "=" + val)
}

func (srv ServerConfig) ExpandStdio() (string, []string, map[string]string) {
	cmd, err := ExpandHome(srv.Command)
	if err != nil {
		cmd = srv.Command
	}
	args := make([]string, 0, len(srv.Args))
	for _, a := range srv.Args {
		if exp, err := ExpandHome(a); err == nil {
			args = append(args, exp)
		} else {
			args = append(args, a)
		}
	}
	var env map[string]string
	if len(srv.Env) > 0 {
		env = make(map[string]string, len(srv.Env))
		for k, v := range srv.Env {
			if exp, err := ExpandHome(v); err == nil {
				env[k] = exp
			} else {
				env[k] = v
			}
		}
	}
	return cmd, args, env
}
