package oauth

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// holdLock takes the lock of the vault like a command that hangs while it has it.
func holdLock(t *testing.T, st *Store) (release func()) {
	t.Helper()
	other, err := os.OpenFile(filepath.Join(st.dir, "vault.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	release = func() { other.Close() }
	t.Cleanup(release)
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return release
}

func setPatience(t *testing.T, limit time.Duration) {
	t.Helper()
	was := lockLimit
	t.Cleanup(func() { lockLimit = was })
	lockLimit = limit
}

func TestReadersDoNotWaitForTheLock(t *testing.T) {
	setPatience(t, time.Minute)
	st := signedIn(t, "")
	release := holdLock(t, st)
	wrote := make(chan error, 1)
	go func() {
		wrote <- st.Put(TokenRecord{ServerID: "linear", UpstreamURL: notionURL, AccessToken: "linear-1"})
	}()
	read := make(chan string, 1)
	go func() {
		rec := TokenRecord{}
		for start := time.Now(); time.Since(start) < 200*time.Millisecond; { // by then, the writer waits
			rec, _ = st.Get("notion", notionURL)
		}
		read <- rec.AccessToken
	}()
	select {
	case token := <-read:
		if token != "access-0" {
			t.Errorf("a reader got %q", token)
		}
	case <-time.After(20 * time.Second):
		t.Error("a reader waits for the lock")
	}
	release()
	if err := <-wrote; err != nil {
		t.Fatal(err)
	}
	if _, ok := st.Get("linear", notionURL); !ok {
		t.Error("the writer did not go on")
	}
}

func TestWritersDoNotWaitForGood(t *testing.T) {
	st := signedIn(t, "")
	release := holdLock(t, st)
	setPatience(t, 100*time.Millisecond)
	ran := false
	work := func(*Writer) error { ran = true; return nil }
	if err := st.WithWriteLock(work); !errors.Is(err, ErrBusy) || ran {
		t.Fatalf("a writer that hangs: %v, ran %v", err, ran)
	}
	lockLimit = time.Minute
	time.AfterFunc(50*time.Millisecond, release)
	if err := st.WithWriteLock(work); err != nil || !ran {
		t.Fatalf("a writer that is done after a moment: %v, ran %v", err, ran)
	}
}

// The tokens of a new sign-in come only once, so they wait for longer than everything else.
func TestNewSignInWaitsLonger(t *testing.T) {
	st := signedIn(t, "")
	release := holdLock(t, st)
	setPatience(t, time.Second)
	saved := make(chan error, 1)
	go func() {
		saved <- st.Put(TokenRecord{ServerID: "linear", UpstreamURL: notionURL, AccessToken: "linear-1"})
	}()
	if err := st.Delete("notion", notionURL); !errors.Is(err, ErrBusy) {
		t.Errorf("a sign-out: %v", err)
	}
	if err := st.PutHeader("secret:/mcpscope/headers/sentry/key", notionURL, "key-1"); !errors.Is(err, ErrBusy) {
		t.Errorf("a key: %v", err)
	}
	release()
	if err := <-saved; err != nil {
		t.Errorf("the new sign-in is lost: %v", err)
	}
}
