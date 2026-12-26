package oauth

import (
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// TokenRecord stores OAuth 2.1 credentials for one (serverID, upstreamURL) binding.
type TokenRecord struct {
	ServerID      string    `json:"server_id"`
	UpstreamURL   string    `json:"upstream_url"`
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token,omitempty"`
	TokenType     string    `json:"token_type,omitempty"`
	Scope         string    `json:"scope,omitempty"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	Issuer        string    `json:"issuer,omitempty"`
	TokenEndpoint string    `json:"token_endpoint,omitempty"`
	ClientID      string    `json:"client_id,omitempty"`
	RedirectURI   string    `json:"redirect_uri,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
	SignedInAt    time.Time `json:"signed_in_at,omitzero"` // see Since
}

// Since is when the person signed in or saved the key. New tokens for the same sign-in do not move it. A
// record of MCPScope 0.3 has only the time of its last change.
func (r TokenRecord) Since() time.Time { return cmp.Or(r.SignedInAt, r.UpdatedAt) }

// IsExpired reports whether the access token is expired or within the proactive refresh window.
func (r TokenRecord) IsExpired(skew time.Duration) bool {
	if r.AccessToken == "" {
		return true
	}
	if r.ExpiresAt.IsZero() {
		return false
	}
	return time.Now().Round(0).Add(skew).After(r.ExpiresAt.Round(0))
}

// Store persists TokenRecords encrypted at rest with AES-256-GCM (0700 dir / 0600 files).
type Store struct {
	mu      sync.Mutex
	dir     string
	away    string // see findStore
	keyPath string
	encPath string
	records map[string]TokenRecord
	file    os.FileInfo
	renewed map[string]renewedSignIn // what is not in the file yet, by the same key, see replace
}

// NewStore opens or initializes the encrypted token vault inside stateDir.
func NewStore(stateDir string) (*Store, error) {
	dir, away, there := findStore(stateDir)
	manifest.KeepPrivate(cmp.Or(stateDir, manifest.DefaultStateDir()))
	var err error
	if !there { // MkdirAll calls a folder that a sandbox hides, and a link to a disk that is away, a file that exists
		if err = manifest.PrivateDir(dir); err != nil {
			return nil, fmt.Errorf("create state dir %s: %w", dir, err)
		}
	}
	s := &Store{
		dir:     dir,
		away:    away,
		keyPath: filepath.Join(dir, "vault.key"),
		encPath: filepath.Join(dir, "tokens.enc"),
		records: map[string]TokenRecord{},
		renewed: map[string]renewedSignIn{},
	}
	for try := range 3 {
		time.Sleep(time.Duration(try) * 50 * time.Millisecond) // somebody can put the store and its key back one after the other
		if err = s.load(); err == nil {
			return s, nil
		}
	}
	return nil, s.damage(err)
}

// BindingKey binds credentials to both serverID and canonical upstream URL so
// changing a server's URL never leaks an existing token to a different origin.
func BindingKey(serverID, upstreamURL string) string {
	canon, err := manifest.CanonicalUpstreamURL(upstreamURL)
	if err != nil {
		canon = upstreamURL
	}
	sum := sha256.Sum256([]byte(serverID + "\x00" + canon))
	return hex.EncodeToString(sum[:])
}

// Get returns what the file has. While nobody can read the file, it returns what was there before: a
// server without its sign-in would look like one that somebody signed out of.
func (s *Store) Get(serverID, upstreamURL string) (TokenRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := BindingKey(serverID, upstreamURL)
	if err := s.reloadIfChangedLocked(); err != nil {
		if unsaved, ok := s.renewed[key]; ok {
			return unsaved.rec, true
		}
	}
	rec, ok := s.records[key]
	return rec, ok
}

// Check returns the error of a file that nobody can read now.
func (s *Store) Check() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.damage(s.reloadIfChangedLocked())
}

// CanSave says why a new sign-in could not be saved now. It changes nothing.
func (s *Store) CanSave() error { return s.WithWriteLock((*Writer).CanSave) }

// WithWriteLock serializes read-modify-write transactions across daemon and CLI
// processes. The callback must use the supplied writer, never reenter Store.
func (s *Store) WithWriteLock(fn func(*Writer) error) error {
	return s.write(context.Background(), lockLimit, fn)
}

// write takes the mutex only when it has the lock. Another process can keep the lock for long, and
// Get, which needs the mutex, must not wait for that.
func (s *Store) write(ctx context.Context, limit time.Duration, fn func(*Writer) error) error {
	return withVaultLock(ctx, s.dir, limit, func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := s.loadLocked(); err != nil {
			return s.damage(err)
		}
		defer func() { s.file = nil }() // Reload after a failed write or external rollback.
		return fn(&Writer{s})
	})
}

// ErrBusy ends the wait for the vault when another process does not let go of it.
var ErrBusy = errors.New("another mcpscope command uses the key store, so nothing was changed here. Try again when it is done, or stop it when it hangs")

// lockLimit is the patience of a writer that finds the vault locked. A status request can wait behind
// a sign-out, and the commands give the service only 3 to 5 seconds. It is a variable for the test.
var lockLimit = 2 * time.Second

// WithVaultLock also protects restore, which may need to replace an unreadable vault.
func WithVaultLock(dir string, fn func() error) error {
	return withVaultLock(context.Background(), dir, lockLimit, fn)
}

func withVaultLock(ctx context.Context, dir string, limit time.Duration, fn func() error) error {
	_, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) && gone(dir).Err == nil {
		if err = manifest.PrivateDir(dir); err != nil {
			return err
		}
	}
	if err != nil {
		return unwritable(dir, err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "vault.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return unwritable(dir, err)
	}
	defer f.Close()
	ctx, done := context.WithTimeoutCause(ctx, limit, ErrBusy)
	defer done()
	if err = waitForLock(ctx, int(f.Fd())); err != nil {
		return err
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

// waitForLock tries at least once, and then until the end of ctx.
func waitForLock(ctx context.Context, fd int) error {
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return fmt.Errorf("lock the key store: %w", err)
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

type Writer struct{ s *Store }

func (w *Writer) Path() string { return w.s.encPath }

// CanSave is for somebody who has to know it before the first change.
func (w *Writer) CanSave() error {
	if err := w.s.checkKey(); err != nil {
		return err
	}
	probe, err := os.CreateTemp(w.s.dir, ".vault-*.tmp")
	if err != nil {
		return unwritable(w.s.dir, err)
	}
	return errors.Join(probe.Close(), os.Remove(probe.Name()))
}

func (w *Writer) put(rec TokenRecord) error {
	rec.UpdatedAt = time.Now().UTC()
	rec.SignedInAt = rec.UpdatedAt
	w.s.records[BindingKey(rec.ServerID, rec.UpstreamURL)] = rec
	return w.s.saveLocked()
}

// newSignIn has more patience than other writers: a sign-in in the browser gives its tokens only once, and
// nobody waits behind it. The end of ctx ends the wait.
func (s *Store) newSignIn(ctx context.Context, save func(*Writer) error) error {
	return s.write(ctx, 5*lockLimit, save)
}

func (s *Store) Put(rec TokenRecord) error {
	return s.newSignIn(context.Background(), func(w *Writer) error { return w.put(rec) })
}

func (s *Store) Delete(serverID, upstreamURL string) error {
	return s.WithWriteLock(func(w *Writer) error {
		key := BindingKey(serverID, upstreamURL)
		if _, ok := s.records[key]; !ok {
			for k, r := range s.records {
				if r.ServerID == serverID {
					delete(s.records, k)
				}
			}
		} else {
			delete(s.records, key)
		}
		return s.saveLocked()
	})
}

func HeaderServerID(ref string) string { return "hdr:" + ref }
func (w *Writer) PutHeader(ref, upstreamURL, secretValue string) error {
	if !strings.HasPrefix(ref, manifest.VaultedHeaderPrefix) || !manifest.IsSafeSecretRef(ref) || strings.TrimSpace(ref) != ref || secretValue == "" || strings.ContainsAny(secretValue, "\r\n") {
		return errors.New("invalid vaulted header reference or value")
	}
	if err := manifest.ValidateURL(upstreamURL, false); err != nil {
		return err
	}
	return w.put(TokenRecord{ServerID: HeaderServerID(ref), UpstreamURL: upstreamURL, AccessToken: secretValue})
}

func (s *Store) PutHeader(ref, upstreamURL, secretValue string) error {
	return s.WithWriteLock(func(w *Writer) error { return w.PutHeader(ref, upstreamURL, secretValue) })
}

func (s *Store) GetHeader(ref, upstreamURL string) (string, bool) {
	rec, ok := s.Get(HeaderServerID(ref), upstreamURL)
	return rec.AccessToken, ok && rec.AccessToken != ""
}

func (w *Writer) DeleteHeader(ref, upstreamURL string) error {
	delete(w.s.records, BindingKey(HeaderServerID(ref), upstreamURL))
	return w.s.saveLocked()
}

func (s *Store) DeleteHeader(ref, upstreamURL string) error {
	return s.WithWriteLock(func(w *Writer) error {
		return w.DeleteHeader(ref, upstreamURL)
	})
}

func (s *Store) HasAllVaultedHeaders(srv manifest.ServerConfig) bool {
	if srv.EffectiveAuthTier() != "vaulted_header" {
		return false
	}
	found := false
	for _, ref := range srv.Headers {
		switch {
		case strings.HasPrefix(ref, manifest.VaultedHeaderPrefix):
			if _, ok := s.GetHeader(ref, srv.URL); !ok {
				return false
			}
			found = true
		case strings.HasPrefix(ref, "${") && strings.HasSuffix(ref, "}") && manifest.IsSafeSecretRef(ref):
			if os.Getenv(ref[2:len(ref)-1]) == "" {
				return false
			}
		}
	}
	return found
}

func (s *Store) reloadIfChangedLocked() error {
	fi, err := os.Stat(s.encPath)
	if err == nil && s.file != nil && os.SameFile(fi, s.file) && fi.ModTime().Equal(s.file.ModTime()) && fi.Size() == s.file.Size() {
		return nil
	}
	return s.loadLocked()
}

// checkKey is for a key without a store: nobody has looked at it yet.
func (s *Store) checkKey() error {
	_, err := s.loadKey(false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return s.damage(err)
}

func (s *Store) loadKey(create bool) ([]byte, error) {
	raw, err := readFile(s.keyPath)
	if err == nil {
		if key := ParseKey(raw); key != nil {
			return key, nil
		}
		return nil, fmt.Errorf("corrupt vault key at %s", s.keyPath)
	}
	if !create || !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	if err := atomicWrite(s.keyPath, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

// ParseKey returns the key in the file of a key, or nil when nobody can use it.
func ParseKey(raw []byte) []byte {
	if key, err := hex.DecodeString(string(raw)); err == nil && len(key) == 32 {
		return key
	}
	if len(raw) == 32 {
		return raw
	}
	return nil
}

// readFile refuses a device. Some sandboxes put an empty one in the place of a file, and what it has would look like a
// damaged store.
func readFile(path string) ([]byte, error) {
	if fi, err := os.Stat(path); err == nil && fi.Mode()&os.ModeDevice != 0 {
		return nil, &os.PathError{Op: "read", Path: path, Err: syscall.EPERM}
	}
	return os.ReadFile(path)
}

func (s *Store) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// loadLocked puts the renewed sign-ins on top of what is in the file.
func (s *Store) loadLocked() error {
	if err := s.readLocked(); err != nil {
		return err
	}
	s.addRenewedLocked()
	return nil
}

// readLocked takes over what is in the file. When that fails, the store keeps what it had.
func (s *Store) readLocked() (err error) {
	had := s.records
	defer func() {
		if err != nil {
			s.records = had
		}
	}()
	s.file = nil
	s.records = map[string]TokenRecord{}
	fi, err := os.Stat(s.encPath)
	var blob []byte
	if err == nil {
		blob, err = readFile(s.encPath)
	}
	if errors.Is(err, os.ErrNotExist) {
		if d := gone(s.encPath); d.Err != nil {
			return d
		}
		return nil
	}
	if err != nil {
		return err
	}
	key, err := s.loadKey(false)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonceSize := gcm.NonceSize()
	if len(blob) < nonceSize {
		return fmt.Errorf("corrupt encrypted token store %s", s.encPath)
	}
	plain, err := gcm.Open(nil, blob[:nonceSize], blob[nonceSize:], nil)
	if err != nil {
		return fmt.Errorf("decrypt token store %s: %w", s.encPath, err)
	}
	var loaded map[string]TokenRecord
	if err := json.Unmarshal(plain, &loaded); err != nil {
		return fmt.Errorf("decode token store: %w", err)
	}
	if loaded != nil {
		s.records = loaded
	}
	s.file = fi
	return nil
}

func (s *Store) saveLocked() error {
	key, err := s.loadKey(true)
	if err != nil {
		return s.damage(err)
	}
	plain, err := json.Marshal(s.records)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return err
	}
	sealed := gcm.Seal(nonce, nonce, plain, nil)
	if err := atomicWrite(s.encPath, sealed, 0o600); err != nil {
		return err
	}
	clear(s.renewed) // they were in records since loadLocked
	if fi, err := os.Stat(s.encPath); err == nil {
		s.file = fi
	}
	return nil
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".vault-*.tmp")
	if err != nil {
		return unwritable(dir, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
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

func (s *Store) ClearHeaders(srv manifest.ServerConfig) error {
	return s.WithWriteLock(func(w *Writer) error {
		for _, ref := range srv.Headers {
			if strings.HasPrefix(ref, manifest.VaultedHeaderPrefix) {
				delete(s.records, BindingKey(HeaderServerID(ref), srv.URL))
			}
		}
		return s.saveLocked()
	})
}

// SetHeaderAndSave restores the old binding if publishing its reference fails.
func (w *Writer) SetHeaderAndSave(ref, upstreamURL, value string, save func() error) error {
	key := BindingKey(HeaderServerID(ref), upstreamURL)
	old, exists := w.s.records[key]
	if err := w.PutHeader(ref, upstreamURL, value); err != nil {
		return err
	}
	if err := save(); err != nil {
		if exists {
			w.s.records[key] = old
		} else {
			delete(w.s.records, key)
		}
		if back := w.s.saveLocked(); back != nil {
			return fmt.Errorf("%w. The new key is in the key store already, and it could not go back: %w. Run the command again", err, back)
		}
		return err
	}
	return nil
}
