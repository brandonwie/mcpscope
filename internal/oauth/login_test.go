package oauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeBrowser takes the place of the program that opens web pages, and returns the pages that it got.
func fakeBrowser(t *testing.T) (opened func() string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "opened")
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(fmt.Sprintf("#!/bin/sh\necho \"$1\" >> %q\n", log)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return func() string { raw, _ := os.ReadFile(log); return string(raw) }
}

// freePort is out of the range from which the system gives a port to everybody who asks for any.
func freePort(t *testing.T) int {
	t.Helper()
	for range 100 {
		port := 20000 + rand.IntN(10000)
		if ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			_ = ln.Close()
			return port
		}
	}
	t.Fatal("no free port")
	return 0
}

// lastPage comes back with a code, as the browser does at the end of a sign-in, and returns the page that it gets. The code
// is 0 when there is none.
func lastPage(start *LoginStartResult) (code int, text string) {
	page, err := url.Parse(start.AuthURL)
	if err != nil {
		return 0, err.Error()
	}
	back := strings.Replace(start.RedirectURI, "http://localhost:", "http://127.0.0.1:", 1)
	resp, err := http.Get(back + "?" + url.Values{"code": {"code-1"}, "state": {page.Query().Get("state")}}.Encode())
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err.Error()
	}
	return resp.StatusCode, strings.TrimSpace(string(raw))
}

// slowAt makes the server take long for its first answer at a path. there is closed when a sign-in waits for it. The answer
// also comes when that sign-in is over by then.
func slowAt(m *Manager, path string) (there chan struct{}) {
	web, there := m.HTTPClient.Transport, make(chan struct{})
	var asked atomic.Bool
	m.HTTPClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == path && asked.CompareAndSwap(false, true) {
			close(there)
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		}
		return web.RoundTrip(r.WithContext(context.WithoutCancel(r.Context())))
	})
	return there
}

type readBody struct {
	io.ReadCloser
	tell func()
}

func (b readBody) Close() error { defer b.tell(); return b.ReadCloser.Close() }

// hasTokens returns a channel that is closed when a sign-in has its tokens and only has to save them.
func hasTokens(m *Manager) <-chan struct{} {
	web, here := m.HTTPClient.Transport, make(chan struct{})
	m.HTTPClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		resp, err := web.RoundTrip(r)
		if err == nil && r.URL.Path == "/token" {
			resp.Body = readBody{resp.Body, sync.OnceFunc(func() { close(here) })}
		}
		return resp, err
	})
	return here
}

// Somebody ends a sign-in while it still asks the server who can sign in there. Then it opens no page and keeps no port, also
// when the answer of the server comes a moment later.
func TestSignInThatEndsBeforeItsPage(t *testing.T) {
	for name, tc := range map[string]struct {
		act  func(m *Manager, address string, port int, leave func()) error
		want error
	}{
		"nobody wants the server": {func(m *Manager, _ string, _ int, _ func()) error { m.CancelLogin("notion"); return nil }, serverChanged},
		"a sign-out":              {func(m *Manager, address string, _ int, _ func()) error { return m.Logout("notion", address) }, signedOut},
		"another sign-in": {func(m *Manager, address string, port int, _ func()) error {
			next, err := m.StartLoginWithOptions(context.Background(), "notion", address, LoginOptions{NoBrowser: true, CallbackPort: port})
			if err != nil {
				return err
			}
			if code, page := lastPage(next); code != http.StatusOK {
				return fmt.Errorf("HTTP %d: %s", code, page)
			}
			return nil
		}, newerLogin},
		"the end of the service": {func(m *Manager, _ string, _ int, _ func()) error { m.Close(); return nil }, serviceEnded},
		"nobody waits for it": {func(m *Manager, _ string, _ int, leave func()) error {
			login := m.activeLogins["notion"][0]
			leave()
			<-login.ctx.Done()
			return nil
		}, context.Canceled},
	} {
		for _, path := range []string{"/.well-known/oauth-protected-resource", "/register"} {
			t.Run(name+path, func(t *testing.T) {
				opened, port := fakeBrowser(t), freePort(t)
				m, own := signInServer(t, false, nil)
				there := slowAt(m, path)
				ctx, leave := context.WithCancel(context.Background())
				defer leave()
				ended := make(chan error, 1)
				go func() {
					_, err := m.StartLoginWithOptions(ctx, "notion", own+"/mcp", LoginOptions{CallbackPort: port})
					ended <- err
				}()
				select {
				case <-there:
				case err := <-ended:
					t.Fatal(err)
				}
				if err := tc.act(m, own+"/mcp", port, leave); err != nil {
					t.Error(err)
				}
				if err := <-ended; !errors.Is(err, tc.want) {
					t.Errorf("the sign-in ended with the error %v, want %v", err, tc.want)
				}
				m.Close()
				if pages := opened(); pages != "" {
					t.Errorf("the browser got %s", pages)
				}
				if ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port)); err != nil {
					t.Errorf("the sign-in keeps its port: %v", err)
				} else {
					_ = ln.Close()
				}
			})
		}
	}
}

// Another command has the key store when the browser comes back. Whoever ends the sign-in now has the last word: the person
// reads why, and nothing is saved when the key store is free again.
func TestSignInThatEndsBeforeItIsSaved(t *testing.T) {
	for name, tc := range map[string]struct {
		act  func(m *Manager)
		want error
	}{
		"nobody wants the server": {func(m *Manager) { m.CancelLogin("notion") }, serverChanged},
		"the end of the service":  {(*Manager).Close, serviceEnded},
	} {
		t.Run(name, func(t *testing.T) {
			m, own := signInServer(t, false, nil)
			var ready atomic.Bool
			m.OnAuthReady = func(string) { ready.Store(true) }
			here := hasTokens(m)
			start, err := m.StartLogin(context.Background(), "notion", own+"/mcp", true)
			if err != nil {
				t.Fatal(err)
			}
			release := holdLock(t, m.Store)
			page := make(chan string, 1)
			go func() {
				code, text := lastPage(start)
				page <- fmt.Sprintf("HTTP %d: %s", code, text)
			}()
			<-here
			tc.act(m)
			if got, want := <-page, fmt.Sprintf("HTTP %d: %v", http.StatusConflict, tc.want); got != want {
				t.Errorf("the page is\n%s, want\n%s", got, want)
			}
			release()
			m.Close()
			if _, saved := m.Store.Get("notion", own+"/mcp"); saved || ready.Load() {
				t.Errorf("it is over, but it is saved: %v, and the service knows of a new account: %v", saved, ready.Load())
			}
		})
	}
}

// Somebody signs out while the tokens of a sign-in wait for the key store. When the sign-out is done, nothing brings the
// account back.
func TestSignOutDuringTheEndOfASignIn(t *testing.T) {
	m, own := signInServer(t, false, nil)
	here := hasTokens(m)
	start, err := m.StartLogin(context.Background(), "notion", own+"/mcp", true)
	if err != nil {
		t.Fatal(err)
	}
	release := holdLock(t, m.Store)
	page := make(chan string, 1)
	go func() {
		_, text := lastPage(start)
		page <- text
	}()
	<-here
	time.Sleep(100 * time.Millisecond) // by then, it waits for the lock
	release()
	if err := m.Logout("notion", own+"/mcp"); err != nil {
		t.Fatal(err)
	}
	text := <-page
	if _, saved := m.Store.Get("notion", own+"/mcp"); saved {
		t.Errorf("the account is back after the sign-out, and the page is\n%s", text)
	}
}

// A command can change the settings a moment before the service looks at them again. So a sign-in asks before each step.
func TestSignInThatNobodyWantsAnyMore(t *testing.T) {
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/register", "/token"} {
		t.Run(path, func(t *testing.T) {
			opened := fakeBrowser(t)
			m, own := signInServer(t, false, nil)
			web := m.HTTPClient.Transport
			var changed atomic.Bool
			m.HTTPClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == path {
					changed.Store(true)
				}
				return web.RoundTrip(r)
			})
			start, err := m.StartLoginWithOptions(context.Background(), "notion", own+"/mcp", LoginOptions{Wanted: func() bool { return !changed.Load() }})
			if path != "/token" {
				if !errors.Is(err, serverChanged) || opened() != "" {
					t.Errorf("the error is %v, and the browser got %q", err, opened())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			code, page := lastPage(start)
			if _, saved := m.Store.Get("notion", own+"/mcp"); saved || code != http.StatusConflict || page != serverChanged.Error() {
				t.Errorf("saved: %v, and the page is HTTP %d: %s", saved, code, page)
			}
		})
	}
}

// Somebody signs in again right after a sign-in, for example with another account. The first one still cleans up then.
func TestSignInRightAfterAnother(t *testing.T) {
	m, own := signInServer(t, false, nil)
	defer m.Close()
	var starts [2]*LoginStartResult
	for i := range starts {
		var err error
		if starts[i], err = m.StartLogin(context.Background(), "notion", own+"/mcp", true); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			time.Sleep(time.Second)
		}
		if code, page := lastPage(starts[i]); code != http.StatusOK {
			t.Errorf("sign-in %d: HTTP %d: %s", i+1, code, page)
		}
	}
}

// A sign-in waits in the browser, and somebody starts another one. The server can refuse that one until it has a page of its own. So
// the first one ends then, and not before.
func TestSecondSignInThatTheServerRefuses(t *testing.T) {
	m, own := signInServer(t, false, nil)
	defer m.Close()
	web := m.HTTPClient.Transport
	var refuses atomic.Bool
	m.HTTPClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/register" && refuses.Load() {
			return nil, errors.New("too many requests")
		}
		return web.RoundTrip(r)
	})
	start := func() (*LoginStartResult, error) {
		return m.StartLogin(context.Background(), "notion", own+"/mcp", true)
	}
	first, err := start()
	if err != nil {
		t.Fatal(err)
	}
	refuses.Store(true)
	if _, err := start(); err == nil {
		t.Fatal("the server refuses the second sign-in, and it starts")
	}
	if code, page := lastPage(first); code != http.StatusOK {
		t.Errorf("the first sign-in is over: HTTP %d: %s", code, page)
	}
	refuses.Store(false)
	var next [2]*LoginStartResult
	for i := range next {
		if next[i], err = start(); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []int{0, http.StatusOK} {
		if code, page := lastPage(next[i]); code != want {
			t.Errorf("sign-in %d of 2: HTTP %d: %s, want HTTP %d", i+1, code, page, want)
		}
	}
}

// Whatever comes at the same time, nothing hangs, and nothing of a sign-in stays after the last sign-out.
func TestSignInsAndSignOutsAtOnce(t *testing.T) {
	setPatience(t, time.Minute)
	m, own := signInServer(t, false, nil)
	signIn := func() {
		start, err := m.StartLogin(context.Background(), "notion", own+"/mcp", true)
		if err == nil {
			lastPage(start)
		} else if !errors.As(err, new(Ended)) {
			t.Error(err)
		}
	}
	signOut := func() {
		if err := m.Logout("notion", own+"/mcp"); err != nil {
			t.Error(err)
		}
	}
	var all sync.WaitGroup
	for i := range 24 {
		all.Add(1)
		go func() {
			defer all.Done()
			[]func(){signIn, signOut, signIn, func() { m.CancelLogin("notion") }}[i%4]()
		}()
	}
	all.Wait()
	signOut()
	m.Close()
	if _, saved := m.Store.Get("notion", own+"/mcp"); saved || len(m.activeLogins) > 0 {
		t.Errorf("signed in: %v, and %d servers have a sign-in that goes on", saved, len(m.activeLogins))
	}
	if _, err := m.StartLogin(context.Background(), "notion", own+"/mcp", true); !errors.Is(err, serviceEnded) {
		t.Errorf("a sign-in after the end of the service: %v", err)
	}
}
