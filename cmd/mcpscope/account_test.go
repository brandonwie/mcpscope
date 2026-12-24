package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/oauth"
)

// Every command takes the name that people see. The ID that the service uses still works.
func TestServersByNameOrID(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	var calls []string
	fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			calls = append(calls, r.URL.String())
		}
		_, _ = io.WriteString(w, `{"success":true,"data":{}}`)
	})
	for _, tc := range []struct{ line, call string }{
		{"broker login %s --no-browser", "/api/v1/servers/linear-team/login"},
		{"broker logout %s", "/api/v1/servers/linear-team/logout"},
		{"cache clear --server %s", "/api/v1/cache/clear?server=linear-team"},
	} {
		for _, ref := range []string{"linear", "linear-team"} {
			calls = nil
			succeeds(t, fmt.Sprintf(tc.line, ref))
			if len(calls) != 1 || calls[0] != tc.call {
				t.Errorf(tc.line+": the service got %q, want %q", ref, calls, tc.call)
			}
		}
		refuses(t, fmt.Sprintf(tc.line, "linea"), `Did you mean "linear"?`)
	}
}

func TestLoginOverSSH(t *testing.T) {
	for _, tc := range []struct {
		about, server, id string
		status            string // what the other computer does for `mcpscope status --json`
		noBrowser, asJSON bool
	}{
		{"an old version there", "notion", "notion", "exit 2", false, false},
		{"another ID there", "linear", "linear-team", `echo '{"catalog":[{"name":"linear","broker_id":"linear-team"}]}'`, true, true},
	} {
		t.Run(tc.about, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := ln.Addr().(*net.TCPAddr).Port
			_ = ln.Close()
			dir := t.TempDir()
			signed, opened, tunnel := filepath.Join(dir, "signed"), filepath.Join(dir, "opened"), filepath.Join(dir, "tunnel")
			stub := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			stub("ssh", fmt.Sprintf(`case "$*" in
-N*%[1]d:127.0.0.1:%[1]d*) touch %[3]q; exec sleep 20;;
*"mcpscope status --json") %[5]s;;
*"broker login %[4]s --no-browser --json") echo '{"auth_url":"https://login.example.com/x","redirect_uri":"http://127.0.0.1:%[1]d/oauth/callback"}';;
*"broker status --json") [ -e %[2]q ] && s=authenticated || s=sign_in_required
  echo "{\"reachable\":true,\"servers\":[{\"id\":\"%[4]s\",\"oauth_status\":\"$s\"}]}";;
*) echo "unexpected: $*" >&2; exit 9;;
esac
`, port, signed, tunnel, tc.id, tc.status))
			for _, name := range []string{"open", "xdg-open"} {
				stub(name, fmt.Sprintf("[ \"$1\" = https://login.example.com/x ] && touch %q %q\n", signed, opened))
			}
			t.Setenv("PATH", dir+":/usr/bin:/bin")
			go func() { // the other end of the tunnel, and without a browser also the person who uses the link
				for i := 0; i < 100; i++ {
					if _, err := os.Stat(tunnel); err == nil {
						if fwd, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
							time.Sleep(300 * time.Millisecond)
							if tc.noBrowser {
								_ = os.WriteFile(signed, nil, 0o600)
							}
							time.Sleep(3 * time.Second)
							_ = fwd.Close()
						}
						return
					}
					time.Sleep(50 * time.Millisecond)
				}
			}()
			login := func(host, server string) (string, error) {
				return capture(t, func() error { return loginOverSSH(host, server, tc.noBrowser, tc.asJSON, 50*time.Millisecond) })
			}
			out, err := login("box", tc.server)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			var got oauth.LoginStartResult
			if tc.asJSON { // one object and nothing else, for the program that shows the link
				if err := json.Unmarshal([]byte(out), &got); err != nil || got.AuthURL != "https://login.example.com/x" || got.BrowserOpened {
					t.Errorf("%v: %s", err, out)
				}
			} else if !strings.Contains(out, "https://login.example.com/x") || !strings.HasSuffix(out, "box is signed in to notion\n") {
				t.Errorf("printed:\n%s", out)
			}
			if _, err := os.Stat(opened); (err == nil) == tc.noBrowser {
				t.Errorf("opened the browser: %v", err == nil)
			}
			if _, err := login("box", tc.server); err == nil || !strings.Contains(err.Error(), "already signed in") {
				t.Errorf("a second sign-in: %v", err)
			}
			for _, bad := range [][2]string{{"-oProxyCommand=x", "notion"}, {"box", "a;b"}, {"box", "stripe"}} {
				if _, err := login(bad[0], bad[1]); err == nil {
					t.Errorf("%v was accepted", bad)
				}
			}
		})
	}
}
