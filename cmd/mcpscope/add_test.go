package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/onboard"
)

// input is the standard input of the commands that follow. It is no terminal.
func input(t *testing.T, text string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input")
	writeFile(t, path, text)
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = file
	t.Cleanup(func() {
		os.Stdin = old
		file.Close()
	})
}

// The first server can come before any other command, and it is off everywhere.
func TestAddTheFirstServer(t *testing.T) {
	home := testHome(t)
	git(t, home, "init", "-q", "web-app")
	succeeds(t, "add notion https://notion.example.com/mcp", "Added notion. It is off in every repository.\n",
		"Sign in with: mcpscope login notion\nThen turn it on in a repository with: mcpscope on notion\n")
	succeeds(t, "adopt "+home+"/web-app")
	succeeds(t, "add linear https://linear.example.com/mcp")
	m := readManifest(t, filepath.Join(home, "manifest.json"))
	if len(m.Servers) != 2 || m.Servers["notion"].EffectiveAuthTier() != "broker" || len(m.Repos["web-app"].Servers) != 0 {
		t.Errorf("the settings are %+v", m)
	}
	t.Chdir(filepath.Join(home, "web-app"))
	succeeds(t, "on notion")
	if text := readFile(t, ".mcp.json"); !strings.Contains(text, "notion") {
		t.Errorf("the agents do not get it:\n%s", text)
	}
}

// Everything behind the dashes belongs to the command, and the flags can stand anywhere before them.
func TestAddALocalServer(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	succeeds(t, "remove playwright")
	out := succeeds(t, "add playwright --json --env LOG_LEVEL=debug --env=FOLDER="+home+"/shots -- npx -y @playwright/mcp --json --env X=1 -- "+home)
	want := manifest.ServerConfig{Transport: "stdio", Command: "npx", Args: []string{"-y", "@playwright/mcp", "--json", "--env", "X=1", "--", "$HOME"},
		Env: map[string]string{"LOG_LEVEL": "debug", "FOLDER": "$HOME/shots"}}
	if got := readManifest(t, path).Servers["playwright"]; !reflect.DeepEqual(got, want) {
		t.Errorf("saved %+v, want %+v", got, want)
	}
	if res := decode[map[string]string](t, out); !reflect.DeepEqual(res, map[string]string{"server": "playwright", "transport": "stdio", "auth_tier": "none"}) {
		t.Errorf("printed %v", res)
	}
	succeeds(t, "add figma -- figma-mcp", "Added figma. It is off in every repository.\nTurn it on in a repository with: mcpscope on figma\n")
}

func TestAddAServerWithAKey(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	input(t, "")
	refuses(t, "add figma https://figma.example.com/mcp --key-header X-Api-Key", "there is no terminal to ask for the key", "--value-stdin")
	refuses(t, "add figma https://figma.example.com/mcp --key-header X-Api-Key --value-stdin", "the key must be one line that is not empty")
	input(t, "private-value\n")
	succeeds(t, "add figma https://figma.example.com/mcp --key-header X-Api-Key --value-stdin", "Added figma. Its key is in the encrypted vault. It is off in every repository.\nTurn it on")
	srv, ref := readManifest(t, path).Servers["figma"], onboard.HeaderRef("figma", "X-Api-Key")
	if srv.AuthTier != "vaulted_header" || !reflect.DeepEqual(srv.Headers, map[string]string{"X-Api-Key": ref}) {
		t.Errorf("saved %+v", srv)
	}
	if key, _ := keyStore(t, home).GetHeader(ref, srv.URL); key != "private-value" {
		t.Errorf("the stored key is %q", key)
	}
	if strings.Contains(readFile(t, path), "private-value") {
		t.Error("the settings have the key")
	}

	// The keys go away again, and a sign-in takes their place.
	succeeds(t, "vault clear-headers figma --sign-in", "Removed the stored keys of figma. If it needs a sign-in: mcpscope login figma")
	if srv = readManifest(t, path).Servers["figma"]; srv.EffectiveAuthTier() != "broker" || len(srv.Headers) != 0 {
		t.Errorf("with a sign-in: %+v", srv)
	}

	input(t, "private-value")
	succeeds(t, "add github-docs https://docs.example.com/mcp --key-header Authorization --value-stdin", "Most servers want the word Bearer and a space in front of the key.")
}

func TestAddAKeyWithoutAKeyStore(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	before := readFile(t, path)
	breakKeyStore(t, home)
	input(t, "private-value")
	refuses(t, "add figma https://figma.example.com/mcp --key-header X-Api-Key --value-stdin", "MCPScope cannot open its encrypted key store, so nothing changed: ")
	if readFile(t, path) != before {
		t.Error("the settings changed")
	}
}

// When a person renames a server in the settings, its key keeps the old name. A new server with that name does not put
// the key of another account in its place.
func TestAddLeavesTheKeyOfARenamedServerAlone(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	const url = "https://figma.example.com/mcp"
	m, ref := readManifest(t, path), onboard.HeaderRef("figma", "X-Api-Key")
	m.Servers["figma-eu"] = manifest.ServerConfig{Transport: "http", URL: url, AuthTier: "vaulted_header", Headers: map[string]string{"X-Api-Key": ref}}
	if err := errors.Join(manifest.Save(path, m), keyStore(t, home).PutHeader(ref, url, "private-value")); err != nil {
		t.Fatal(err)
	}
	input(t, "another-value\n")
	refuses(t, "add figma "+url+" --key-header X-Api-Key --value-stdin", "the name figma is taken, because the key of figma-eu is stored under it. Choose another one")
	input(t, "another-value\n")
	succeeds(t, "add figma-us "+url+" --key-header X-Api-Key --value-stdin", "Added figma-us")
	input(t, "another-value\n")
	succeeds(t, "add figma https://figma.example.org/mcp --key-header X-Api-Key --value-stdin", "Added figma") // each address has its own key
	if key, _ := keyStore(t, home).GetHeader(ref, url); key != "private-value" {
		t.Errorf("figma-eu has the key %q now", key)
	}
}

// breakKeyStore leaves the encrypted file without the key for it.
func breakKeyStore(t *testing.T, home string) {
	t.Helper()
	if err := keyStore(t, home).PutHeader(onboard.HeaderRef("other", "X-Api-Key"), "https://other.example.com/mcp", "other-value"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(manifest.VaultDir(home), "vault.key")); err != nil {
		t.Fatal(err)
	}
}

func TestAddRefuses(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	before := readFile(t, path)
	const key = "ghp" + "_1234567890abcdefghij1234567890" // made up, and in two parts for the scanners
	usage := []struct{ line, want string }{
		{"add", "missing <name>"},
		{"add figma", "add takes a name and an address, or a name, two dashes and a command"},
		{"add https://figma.example.com/mcp figma", "the name of the server comes first"},
		{"add figma figma.example.com/mcp", "starts with https://"},
		{"add figma npx -y figma-mcp", "behind two dashes: mcpscope add <name> -- <command>"},
		{"add figma http://figma.example.com/mcp", "only a server on this computer can have http://"},
		{"add figma ftp://figma.example.com/mcp", "It has to start with https://"},
		{"add figma http://127.0.0.1:8787/mcp/r/web-app/s/notion", "this is an address of MCPScope"},
		{"add figma --", "the command of the server is missing"},
		{"add mcpscope https://figma.example.com/mcp", "MCPScope needs the name mcpscope for itself"},
		{"add -- npx", "add takes a name and an address"},
		{"add fig/ma https://figma.example.com/mcp", "a name has letters"},
		{"add figma https://figma.example.com/mcp --value-stdin", "--value-stdin gives the key for --key-header"},
		{"add figma https://figma.example.com/mcp --env A=b", "--env is for a local server"},
		{"add figma https://figma.example.com/mcp --key-header=", "--key-header is empty"}, // and not a server with a sign-in
		{"add figma --key-header X-Api-Key -- figma-mcp", "--key-header is for a remote server"},
		{"add figma https://figma.example.com/mcp --key-header Host --value-stdin", "belongs to the protocol"},
		{"add figma --env A -- figma-mcp", "--env takes a name and a value"},
		{"add figma --bogus -- figma-mcp", "unknown flag --bogus"},
		// A key can stand in each of these places. The error says where it belongs and does not repeat it.
		{"add figma https://figma.example.com/mcp?api_key=" + key, "mcpscope add figma <address> --key-header <header>"},
		{"add figma https://me:" + key + "@figma.example.com/mcp", "--key-header <header>"},
		{"add figma https://figma.example.com/" + key + "/mcp", "--key-header <header>"},
		{"add figma https://figma.example.com/mcp " + key, "there is a word too much"},
		{"add figma https://figma.example.com/mcp --key-header " + key, "--key-header takes only the name of the header"},
		{"add figma https://figma.example.com/mcp --key-header X-Api-Key=" + key, "--key-header takes only the name of the header"},
		{"add figma -- figma-mcp --token " + key, "Write ${NAME} in its place"},
		{"add figma -- figma-mcp --token=" + key, "Write ${NAME} in its place"},
		{"add figma --env API_KEY=" + key + " -- figma-mcp", "the value of API_KEY looks like a key"},
		{"add figma --env API_KEY=short-one -- figma-mcp", "Write ${NAME} in its place"},
		{"add figma --env " + key + " -- figma-mcp", "--env takes a name and a value"},
		{"add figma --env " + key + "=1 -- figma-mcp", "--env takes a name and a value"},
		{"add " + key + " https://figma.example.com/mcp", "the name looks like a key"},
		{"add figma https://figma.example.com/mcp --key-header X-Api-Key --value-stdin=short-one", "--value-stdin takes no value"},
	}
	for _, name := range []string{"PGPASSWORD", "MYSQL_PWD", "DB_PASS", "GITHUB_PAT", "githubToken", "OPENAI_APIKEY", "AWS_CREDENTIALS"} {
		usage = append(usage, struct{ line, want string }{"add figma --env " + name + "=short-one -- figma-mcp", "the value of " + name + " looks like a key"})
	}
	usage = append(usage, struct{ line, want string }{"add figma --env SESSION_JWT=aaa.bbb.short-one -- figma-mcp", "the value of SESSION_JWT looks like a key"})
	for _, tc := range usage {
		out, err := captureRun(t, strings.Fields(tc.line)...)
		var wrong *usageError
		if !errors.As(err, &wrong) || !strings.Contains(err.Error(), tc.want) || out != "" {
			t.Errorf("%s: got %q and %v, want a usage error with %q", tc.line, out, err, tc.want)
		} else if strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "short-one") {
			t.Errorf("%s repeats the key: %v", tc.line, err)
		}
	}
	refuses(t, "add linear https://other.example.com/mcp", "linear is already in MCPScope (https://linear.example.com/mcp)", "mcpscope remove linear")
	refuses(t, "add playwright -- npx", "playwright is already in MCPScope (a local server)")
	refuses(t, "add linear-team https://other.example.com/mcp", "the name linear-team is taken, because MCPScope uses it in the address of linear")
	refuses(t, "add figma -- figma-mcp --dir=/home/me/notes", "a word of the command has the path of a home folder", "--dir ~/notes in place of --dir=~/notes")
	refuses(t, "add figma --env PATH=/usr/bin:/home/me/bin -- figma-mcp", "the value of PATH has the path of a home folder", "${HOME}")
	if readFile(t, path) != before {
		t.Error("a refused command changed the settings")
	}
	// Settings from an older version can have a key in an address.
	m := readManifest(t, path)
	sentry := m.Servers["sentry"]
	sentry.URL += "?token=short-one"
	m.Servers["sentry"] = sentry
	if err := manifest.Save(path, m); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRun(t, "add", "sentry", "https://sentry.example.com/mcp"); err == nil || !strings.Contains(err.Error(), "sentry is already in MCPScope (https://sentry.example.com/mcp?") || strings.Contains(err.Error(), "short-one") {
		t.Errorf("a server with a key in its address: %v", err)
	}
	// A name in place of the key is what the errors ask for.
	succeeds(t, "add figma --env API_KEY=${FIGMA_KEY} --env PGPASSWORD=${FIGMA_KEY} --env PGPASSFILE=~/.pgpass -- figma-mcp --token ${FIGMA_KEY}",
		"  FIGMA_KEY is not set in this shell. figma needs it where your agents start.\n")
	if out, err := captureRun(t, "add", "loop", "--", "sh", "-c", "for n in 1 2; do echo ${n}; done"); err != nil || strings.Contains(out, "not set") {
		t.Errorf("a variable of a script comes from the script: %s, %v", out, err)
	}
	if srv := readManifest(t, path).Servers["figma"]; !slices.Equal(srv.Args, []string{"--token", "${FIGMA_KEY}"}) || srv.Env["API_KEY"] != "${FIGMA_KEY}" || srv.Env["PGPASSWORD"] != "${FIGMA_KEY}" {
		t.Errorf("saved %+v", srv)
	}
}

// The service remembers a pause by the name of the server.
func TestAddAServerWithThePauseOfAnOldOne(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	writeFile(t, filepath.Join(home, "state", "kills.json"), `{"figma":true,"docs":true}`)
	succeeds(t, "add figma https://figma.example.com/mcp", stillPaused)
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	for _, settings := range []string{"there", "gone"} {
		if settings == "gone" { // somebody starts again, and the service runs on
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		service.calls = nil
		if out := succeeds(t, "add docs https://docs.example.com/mcp"); strings.Contains(out, "paused") || !slices.Contains(service.calls, "/api/v1/servers/docs/enable ") {
			t.Errorf("the settings are %s: the service got %q, and add said:\n%s", settings, service.calls, out)
		}
		succeeds(t, "remove docs")
	}
}

// stillPaused is about figma. Without the service, nobody knows whose pause it is.
const stillPaused = "It is paused, because MCPScope remembers a pause for this name. Allow it with: mcpscope resume figma"

// The service can use other settings, such as while somebody tries something with a second file. A server that has the
// name of the new one there is alive, and it keeps its pause.
func TestAddLeavesThePauseOfOtherSettingsAlone(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	setPatience(t, 50*time.Millisecond)
	realService(t, home)
	const line = "add figma https://figma.example.com/mcp"
	succeeds(t, line)
	succeeds(t, "pause figma")
	second := func(name string) string { return filepath.Join(home, name, "manifest.json") }
	if err := manifest.Save(second("there"), newManifest()); err != nil {
		t.Fatal(err)
	}
	for name, flags := range map[string]string{
		"a new file":                " --manifest " + second("new"),
		"a file":                    " --manifest " + second("there"),
		"a file from a script":      "",
		"a state folder of its own": " --manifest " + second("apart") + " --state-dir " + filepath.Join(home, "apart"),
	} {
		t.Run(name, func(t *testing.T) {
			if flags == "" {
				t.Setenv("MCPSCOPE_MANIFEST", second("script"))
			}
			if out := succeeds(t, line+flags, "Added figma"); strings.Contains(out, "paused") {
				t.Errorf("add speaks about the pause of the other server:\n%s", out)
			}
			if pauses := strings.Join(strings.Fields(readFile(t, filepath.Join(home, "state", "kills.json"))), ""); pauses != `{"figma":true}` {
				t.Errorf("the pauses are %s", pauses)
			}
		})
	}
}

// A service that hangs would end the pause when it goes on, after add said that the server is paused. While add keeps
// everybody else from the settings, it asks only for the one answer that a service always has at once.
func TestAddAsksNothingOfAServiceThatHangs(t *testing.T) {
	home := testHome(t)
	path := saveFixture(t, home)
	writeFile(t, filepath.Join(home, "state", "kills.json"), `{"figma":true}`)
	setPatience(t, 50*time.Millisecond)
	fakeService(t, home, func(_ http.ResponseWriter, r *http.Request) {
		m, err := manifest.Load(path)
		if err != nil || r.URL.Path == "/api/v1/servers" || strings.HasSuffix(r.URL.Path, "/enable") || m.Servers["figma"].URL == "" && r.URL.Path != "/healthz" {
			t.Errorf("the service got %s (%v)", r.URL.Path, err)
		}
		<-r.Context().Done() // until add gives up
	})
	succeeds(t, "add figma https://figma.example.com/mcp", stillPaused, "service did not answer")
}

// Everybody can pause the new server from the moment that the settings have it. So add ends an old pause before
// that, and it leaves a newer one alone.
func TestAddLeavesANewerPauseAlone(t *testing.T) {
	for _, line := range []string{"add figma https://figma.example.com/mcp", "add figma https://figma.example.com/mcp --key-header X-Api-Key --value-stdin"} {
		for old, want := range map[string][]string{
			`{}`:             {"/api/v1/reload "},
			`{"figma":true}`: {"/api/v1/servers/figma/enable ", "/api/v1/reload "},
		} {
			home := testHome(t)
			path, pauses := saveFixture(t, home), filepath.Join(home, "state", "kills.json")
			writeFile(t, pauses, old)
			input(t, "private-value\n")
			service := &serviceState{}
			fakeService(t, home, func(w http.ResponseWriter, r *http.Request) {
				var err error
				switch r.URL.Path {
				case "/api/v1/servers/figma/enable":
					if m, err := manifest.Load(path); err != nil || m.Servers["figma"].URL != "" {
						t.Errorf("the settings have the new server before the old pause ends (%v)", err)
					}
					err = os.WriteFile(pauses, []byte(`{}`), 0o600)
				case "/api/v1/reload": // the app sees the new server, and somebody pauses it
					err = os.WriteFile(pauses, []byte(`{"figma":true}`), 0o600)
				}
				if err != nil {
					t.Error(err)
				}
				service.ServeHTTP(w, r)
			})
			out := succeeds(t, line, "Added figma")
			if !slices.Equal(service.calls, want) || strings.Contains(out, "paused") {
				t.Errorf("%s with the pauses %s: the service got %q, and add said:\n%s", line, old, service.calls, out)
			}
			if got := readFile(t, pauses); got != `{"figma":true}` {
				t.Errorf("%s with the pauses %s: the newer pause is gone: %s", line, old, got)
			}
		}
	}
}

// The service ends the pause of a server that it does not have any more.
func TestAddEndsAnOldPauseInTheService(t *testing.T) {
	home := testHome(t)
	saveFixture(t, home)
	pauses := filepath.Join(home, "state", "kills.json")
	writeFile(t, pauses, `{"figma":true}`)
	realService(t, home)
	if out := succeeds(t, "add figma https://figma.example.com/mcp"); strings.Contains(out, "paused") {
		t.Errorf("the new server is paused:\n%s", out)
	}
	if got := strings.TrimSpace(readFile(t, pauses)); got != "{}" {
		t.Errorf("the pauses are %s", got)
	}
}

// When the server cannot come after all, its old pause is gone, and only a person knows if that one still counts.
func TestAddThatCannotSaveNamesAnOldPause(t *testing.T) {
	home := testHome(t)
	folder := linkSettings(t, saveFixture(t, home))
	writeFile(t, filepath.Join(home, "state", "kills.json"), `{"figma":true}`)
	readOnly(t, folder)
	const line, gone = "add figma https://figma.example.com/mcp", "The pause of an earlier server named figma is gone now. If you bring that server back, pause it again with: mcpscope pause figma"
	if _, err := captureRun(t, strings.Fields(line)...); err == nil || strings.Contains(err.Error(), gone) {
		t.Errorf("without the service the pause stays, but add said: %v", err)
	}
	service := &serviceState{}
	fakeService(t, home, service.ServeHTTP)
	refuses(t, line, "dotfiles", gone)
	if !slices.Equal(service.calls, []string{"/api/v1/servers/figma/enable "}) {
		t.Errorf("the service got %q", service.calls)
	}
}
