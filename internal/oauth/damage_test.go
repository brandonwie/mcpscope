package oauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// The service does not start with a key store that it cannot open. Only its log said why, and every
// command advised to start it.
func TestFindDamage(t *testing.T) {
	home := t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	t.Setenv("HOME", home)
	state := filepath.Join(home, ".mcpscope")
	vault := filepath.Join(state, "vault")
	none := func(when string) {
		t.Helper()
		if d := FindDamage(state); d != (Damage{}) {
			t.Errorf("%s: %+v", when, d)
		}
	}
	none("no folder")
	if exists(state) {
		t.Error("the look made a folder")
	}
	store, err := NewStore(state)
	if err != nil {
		t.Fatal(err)
	}
	none("no store")
	save := func(server string) {
		t.Helper()
		if err := store.Put(TokenRecord{ServerID: server, UpstreamURL: "https://mcp.notion.com/mcp", AccessToken: "made-up"}); err != nil {
			t.Fatal(err)
		}
	}
	save("notion")
	none("a good store")

	file, key := filepath.Join(vault, "tokens.enc"), filepath.Join(vault, "vault.key")
	good, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for name, hurt := range map[string]func() error{
		"one other byte": func() error {
			bad := append([]byte{}, good...)
			bad[len(bad)/2] ^= 0xff
			return os.WriteFile(file, bad, 0o600)
		},
		"a part of it":        func() error { return os.WriteFile(file, good[:5], 0o600) },
		"no key":              func() error { return os.Rename(key, key+".old") },
		"a key that is empty": func() error { return errors.Join(os.Rename(key, key+".old"), os.WriteFile(key, nil, 0o600)) },
	} {
		if err := hurt(); err != nil {
			t.Fatal(err)
		}
		d := FindDamage(state)
		if d.Err == nil || !strings.HasPrefix(d.Why, "The key store in ~/.mcpscope/vault is damaged") || d.Command != "mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged" {
			t.Errorf("%s: %+v", name, d)
		}
		if exists(key + ".old") {
			if err := os.Rename(key+".old", key); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(file, good, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	none("a good store again")

	// The command works as it is, also a second time.
	for _, want := range []string{"vault-damaged", "vault-damaged-2"} {
		if err := os.WriteFile(file, good[:5], 0o600); err != nil {
			t.Fatal(err)
		}
		d := FindDamage(state)
		if out, err := exec.Command("sh", "-c", d.Command).CombinedOutput(); err != nil || !exists(filepath.Join(state, want, "tokens.enc")) {
			t.Fatalf("%s: %v %s", d.Command, err, out)
		}
		none("after " + d.Command)
		save("notion")
		none("a new sign-in")
	}
	if err := errors.Join(os.Rename(vault, vault+"-away"), os.WriteFile(vault, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	const inItsPlace = "mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged-3"
	if _, err := NewStore(state); err == nil || !strings.HasSuffix(err.Error(), inItsPlace) || FindDamage(state).Command != inItsPlace {
		t.Errorf("a file in the place of the folder: %v", err)
	}
	if err := errors.Join(os.Remove(vault), os.Rename(vault+"-away", vault)); err != nil {
		t.Fatal(err)
	}

	if os.Geteuid() == 0 {
		return // root can read everything
	}
	if err := os.Chmod(vault, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(vault, 0o700) })
	d := FindDamage(state)
	if d.Err == nil || d.Why != "MCPScope may not read its key store in ~/.mcpscope/vault" {
		t.Errorf("%+v", d)
	}
	if out, err := exec.Command("sh", "-c", d.Command).CombinedOutput(); err != nil {
		t.Errorf("%s: %v %s", d.Command, err, out)
	}
	none("after " + d.Command)

	// A folder that nobody can make is no folder that a sandbox hides.
	if err := errors.Join(os.Rename(vault, vault+"-away"), os.Chmod(state, 0o500)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(state, 0o700) })
	if err := store.CanSave(); !errors.Is(err, os.ErrPermission) || errors.As(err, new(Damage)) {
		t.Errorf("no right to make the folder: %v", err)
	}
}

// The words for a key store in ~/.mcpscope that nobody can open, read or change.
const (
	damagedStore = "The key store in ~/.mcpscope/vault is damaged, or the key beside it is another one. Put back a copy of it if you have one. " +
		"If not, move it away, restart the service, and sign in to your servers again: mv ~/.mcpscope/vault ~/.mcpscope/vault-damaged"
	noRightToRead = "MCPScope may not read its key store in ~/.mcpscope/vault. " +
		"Give your user the right to do that, and then restart the service: chmod -R u+rwX ~/.mcpscope/vault/"
	noRightToWrite = "MCPScope may not write into its key store in ~/.mcpscope/vault. Give your user the right to do that: chmod -R u+rwX ~/.mcpscope/vault/"
	ofSomebodyElse = "MCPScope may not read its key store in ~/.mcpscope/vault. " +
		"Give your user the right to do that, and then restart the service: sudo chown -R \"$(id -un)\" ~/.mcpscope/vault/"
	keptAway = "The system keeps this program away from the key store in ~/.mcpscope/vault, as it does in a sandbox or for a locked folder. " +
		"The key store itself can be fine. Unlock the folder if it is locked, or look in a normal terminal: mcpscope doctor"
	diskAway = "MCPScope cannot find its key store: ~/.mcpscope/vault is a link to ~/disk, and nothing is there now. " +
		"Connect the disk that it is on, or put it back. Then look again: mcpscope status"
)

// The commands and the service show the errors of the store as they are, so each of them says why and what helps.
// The store can be the only copy: nothing writes into it, and whoever has it open goes on with what it had.
func TestEachErrorOfTheStoreSaysWhatHelps(t *testing.T) {
	// disk puts a folder or a file on a disk, with a link in its place.
	disk := func(path string) (string, error) {
		on := filepath.Join(os.Getenv("HOME"), "disk")
		link, err := filepath.Rel(filepath.Dir(path), on)
		return on, errors.Join(err, os.Rename(path, on), os.Symlink(link, path))
	}
	takeAway := func(path string) error {
		on, err := disk(path)
		return errors.Join(err, os.Rename(on, on+"-away"))
	}
	connect := func(st *Store) error {
		on := filepath.Join(os.Getenv("HOME"), "disk")
		return os.Rename(on+"-away", on)
	}
	hide := func(path string) error {
		return errors.Join(os.Rename(path, path+"-hidden"), os.Symlink(os.DevNull, path))
	}
	show := func(path string) error { return os.Rename(path+"-hidden", path) }
	for name, tc := range map[string]struct {
		hurt         func(st *Store) error
		open, change string                // the errors of somebody who opens the store, and of somebody who changes something in it
		repair       func(st *Store) error // when it is not the command in the error
	}{
		"no key":                  {func(st *Store) error { return os.Remove(st.keyPath) }, damagedStore, damagedStore, nil},
		"a key that is none":      {func(st *Store) error { return os.WriteFile(st.keyPath, []byte("made up"), 0o600) }, damagedStore, damagedStore, nil},
		"another key":             {func(st *Store) error { return os.WriteFile(st.keyPath, []byte(strings.Repeat("ab", 32)), 0o600) }, damagedStore, damagedStore, nil},
		"half a file":             {func(st *Store) error { return os.Truncate(st.encPath, 40) }, damagedStore, damagedStore, nil},
		"nothing in the file":     {func(st *Store) error { return os.Truncate(st.encPath, 0) }, damagedStore, damagedStore, nil},
		"a folder in its place":   {func(st *Store) error { return errors.Join(os.Remove(st.encPath), os.Mkdir(st.encPath, 0o700)) }, damagedStore, damagedStore, nil},
		"no right for the folder": {func(st *Store) error { return os.Chmod(st.dir, 0) }, noRightToRead, noRightToWrite, nil},
		"no right for the file":   {func(st *Store) error { return os.Chmod(st.encPath, 0) }, noRightToRead, noRightToRead, nil},
		"no right for the key":    {func(st *Store) error { return os.Chmod(st.keyPath, 0) }, noRightToRead, noRightToRead, nil},
		"no right to write":       {func(st *Store) error { return os.Chmod(st.dir, 0o500) }, "", noRightToWrite, nil},
		"no right for the lock":   {func(st *Store) error { return os.Chmod(filepath.Join(st.dir, "vault.lock"), 0o400) }, "", noRightToWrite, nil},
		"no right behind a link": {func(st *Store) error {
			on, err := disk(st.dir)
			return errors.Join(err, os.Chmod(on, 0o500))
		}, "", noRightToWrite, nil},
		"no right, because it belongs to somebody else": {func(st *Store) error {
			userID = func() int { return os.Getuid() + 1 }
			return os.Chmod(st.encPath, 0)
		}, ofSomebodyElse, ofSomebodyElse, func(st *Store) error { return os.Chmod(st.encPath, 0o600) }},
		"only a key that is none": {func(st *Store) error {
			return errors.Join(os.Remove(st.encPath), os.WriteFile(st.keyPath, []byte("made up"), 0o600))
		}, "", damagedStore, nil},
		// Some sandboxes show an empty device in the place of a file, and macOS also locks a folder in the Finder.
		"a file that a sandbox hides": {func(st *Store) error { return hide(st.encPath) }, keptAway, keptAway, func(st *Store) error { return show(st.encPath) }},
		"a key that a sandbox hides":  {func(st *Store) error { return hide(st.keyPath) }, keptAway, keptAway, func(st *Store) error { return show(st.keyPath) }},
		"a locked folder": {func(st *Store) error { return exec.Command("chflags", "uchg", st.dir).Run() }, "", keptAway,
			func(st *Store) error { return exec.Command("chflags", "nouchg", st.dir).Run() }},
		"its disk is away": {func(st *Store) error { return takeAway(st.dir) }, diskAway, diskAway, connect},
		"the disk of everything is away": {func(st *Store) error { return takeAway(filepath.Dir(st.dir)) },
			strings.Replace(diskAway, "/vault", "", 1), strings.Replace(diskAway, "/vault", "", 1), connect},
		"the disk of the key is away": {func(st *Store) error { return takeAway(st.keyPath) },
			strings.Replace(diskAway, "/vault", "/vault/vault.key", 1), strings.Replace(diskAway, "/vault", "/vault/vault.key", 1), connect},
	} {
		t.Run(name, func(t *testing.T) {
			if strings.HasPrefix(name, "no right") && os.Geteuid() == 0 {
				t.Skip("root may do everything")
			}
			if name == "a locked folder" && runtime.GOOS != "darwin" {
				t.Skip("only macOS locks a folder without root")
			}
			t.Cleanup(func() { userID = os.Getuid })
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			state := filepath.Join(home, ".mcpscope")
			st, err := NewStore(state)
			if err != nil {
				t.Fatal(err)
			}
			signIn := TokenRecord{ServerID: "notion", UpstreamURL: notionURL, AccessToken: "access-0"}
			sentry := manifest.ServerConfig{URL: "https://sentry.invalid/mcp", Headers: map[string]string{"X-Api-Key": manifest.VaultedHeaderPrefix + "sentry/x-api-key"}}
			setKey := func(value string) error { return st.PutHeader(sentry.Headers["X-Api-Key"], sentry.URL, value) }
			if err := errors.Join(st.Put(signIn), setKey("key-0")); err != nil {
				t.Fatal(err)
			}
			none := func(when string) {
				t.Helper()
				if d := CannotSave(state); d != (Damage{}) {
					t.Errorf("%s: %+v", when, d)
				}
			}
			none("a good store")
			t.Cleanup(func() {
				if tc.repair != nil {
					_ = tc.repair(st)
				}
				_ = os.Chmod(st.dir, 0o700)
			})
			before := filesIn(st.dir)
			if err := tc.hurt(st); err != nil {
				t.Fatal(err)
			}
			if now := filesIn(st.dir); now != nil && tc.repair == nil {
				before = now
			}
			if d := CannotSave(state); tc.open == "" && text(d) != tc.change {
				t.Errorf("nobody can save, but that says %+v", d)
			}

			for what, tries := range map[string]struct {
				err  error
				want string
			}{
				"to open it":        {func() error { _, err := NewStore(state); return err }(), tc.open},
				"a new sign-in":     {st.Put(signIn), tc.change},
				"a sign-out":        {st.Delete("notion", notionURL), tc.change},
				"a new key":         {setKey("key-1"), tc.change},
				"to clear the keys": {st.ClearHeaders(sentry), tc.change},
			} {
				if got := text(tries.err); got != tries.want {
					t.Errorf("%s\ngot  %s\nwant %s", what, got, tries.want)
				}
			}
			if name != "only a key that is none" { // else somebody moved the file away
				expect(t, st, "access-0")
			}

			_, command, _ := strings.Cut(tc.change, ": ")
			if tc.repair != nil {
				command = "the repair"
				err = tc.repair(st)
			} else if out, e := exec.Command("sh", "-c", command).CombinedOutput(); e != nil {
				err = fmt.Errorf("%w %s", e, out)
			}
			if err != nil {
				t.Fatalf("%s: %v", command, err)
			}
			none("after " + command)
			left := st.dir
			if _, moved, ok := strings.Cut(command, "mv ~/.mcpscope/vault ~/"); ok {
				left = filepath.Join(home, moved)
			}
			if now := filesIn(left); !maps.Equal(now, before) {
				t.Errorf("the store changed: %d files, and before that %d", len(now), len(before))
			}
			if st, err = NewStore(state); err != nil {
				t.Fatalf("after %s: %v", command, err)
			}
			if err := errors.Join(st.Put(signIn), setKey("key-2")); err != nil {
				t.Errorf("after %s: %v", command, err)
			}
		})
	}
}

// An old version had the store beside everything else. A person moves only its file away then, and the key that stays
// can be the bad one.
func TestDamagedKeyInTheOldPlace(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	state := filepath.Join(home, ".mcpscope")
	st, err := NewStore(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put(TokenRecord{ServerID: "notion", UpstreamURL: notionURL, AccessToken: "access-0"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tokens.enc", "vault.key"} {
		if err := os.Rename(filepath.Join(st.dir, name), filepath.Join(state, name)); err != nil {
			t.Fatal(err)
		}
	}
	if st, err = NewStore(state); err != nil || st.dir != state {
		t.Fatalf("%s: %v", st.dir, err)
	}
	if err := os.WriteFile(st.keyPath, []byte("made up"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tokens.enc", "vault.key"} {
		_, command, _ := strings.Cut(text(st.CanSave()), "servers again: ")
		if want := "mv ~/.mcpscope/" + name + " ~/.mcpscope/" + name + "-damaged"; command != want {
			t.Fatalf("got  %s\nwant %s", command, want)
		}
		if out, err := exec.Command("sh", "-c", command).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", command, err, out)
		}
	}
	if err := st.CanSave(); err != nil {
		t.Error(err)
	}
}

// A sign-in in the browser ended with an error when nobody could save it. So MCPScope looks before it starts one: the
// server hears of no new client, and a sign-in that waits already goes on, because somebody can repair the store meanwhile.
func TestSignInThatNobodyCouldSave(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	m, own := signInServer(t, false, nil)
	if m.Store, err = NewStore(filepath.Join(home, ".mcpscope")); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.Put(TokenRecord{ServerID: "notion", UpstreamURL: notionURL, AccessToken: "access-0"}); err != nil {
		t.Fatal(err)
	}
	web, clients := m.HTTPClient.Transport, 0
	m.HTTPClient.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/register" {
			clients++
		}
		return web.RoundTrip(r)
	})
	start := func() (*LoginStartResult, error) {
		return m.StartLogin(context.Background(), "linear", own+"/mcp", true)
	}
	defer m.CancelLogin("linear")
	waits, err := start()
	if err != nil {
		t.Fatal(err)
	}
	// finish is what the browser does at the end, and returns the page that it shows then.
	finish := func(started *LoginStartResult) (int, string) {
		t.Helper()
		page, err := url.Parse(started.AuthURL)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.Get(started.RedirectURI + "?" + url.Values{"code": {"code-1"}, "state": {page.Query().Get("state")}}.Encode())
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		text, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, strings.TrimSpace(string(text))
	}

	setPatience(t, 50*time.Millisecond)
	release := holdLock(t, m.Store) // another command hangs
	if _, err := start(); !errors.Is(err, ErrBusy) || clients != 1 {
		t.Errorf("%d clients, and one of them waits already: %v", clients, err)
	}
	release()

	damages := []struct {
		hurt func() error
		want string
	}{
		{func() error { return os.Chmod(m.Store.dir, 0o500) }, noRightToWrite},
		{func() error { return errors.Join(os.Chmod(m.Store.dir, 0o700), os.Remove(m.Store.keyPath)) }, damagedStore},
	}
	if os.Geteuid() == 0 { // root may write everywhere
		damages = damages[1:]
	}
	for _, tc := range damages {
		if err := tc.hurt(); err != nil {
			t.Fatal(err)
		}
		clients = 0
		if _, err := start(); text(err) != "MCPScope did not start this sign-in, because it could not save it: "+tc.want || clients != 0 {
			t.Errorf("%d new clients, and %v", clients, err)
		}
	}
	// The browser can be on another computer, where the command in this text would do harm.
	computer, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	if code, page := finish(waits); code != http.StatusInternalServerError || page != "MCPScope on "+computer+" could not save this sign-in: "+damagedStore {
		t.Errorf("HTTP %d: %s", code, page)
	}

	if err := os.Rename(m.Store.dir, m.Store.dir+"-damaged"); err != nil {
		t.Fatal(err)
	}
	again, err := start()
	if err != nil {
		t.Fatal(err)
	}
	if code, page := finish(again); code != http.StatusOK {
		t.Errorf("HTTP %d: %s", code, page)
	}
	if rec, ok := m.Store.Get("linear", own+"/mcp"); !ok || rec.AccessToken != "made-up" {
		t.Error("the sign-in after the repair is not in the store")
	}
}

// text is empty without an error.
func text(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// filesIn returns the names and the contents of the files of a folder, or nil when nobody may read them.
func filesIn(dir string) map[string]string {
	files := map[string]string{}
	err := filepath.WalkDir(dir+"/", func(path string, d os.DirEntry, err error) error { // the slash follows a link
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		files[path[len(dir):]] = string(raw)
		return err
	})
	if err != nil {
		return nil
	}
	return files
}
