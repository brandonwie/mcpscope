package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"reflect"
	"slices"
	"strings"
	"syscall"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/onboard"
)

// keyChange stores a key for a server, or takes all its keys away.
type keyChange struct {
	path, state    string
	server, header string
	asked          manifest.ServerConfig // the server for which a person typed the key
	confirmed      bool                  // the key may take the place of a sign-in
	clears         bool                  // the keys go away, and there is no header
	signIn         bool                  // without its keys, the server uses a sign-in
}

func setupVault(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	state := stateDirFlag(fs)
	stdin := fs.Bool("value-stdin", false, "set-header: read the key from standard input; in a terminal it asks for the key")
	env := fs.String("from-env", "", "set-header: read the key from this environment `variable`")
	confirm := fs.String("confirm", "", "set-header: accept this `effect`: sign-in, when the key replaces a sign-in")
	signIn := fs.Bool("sign-in", false, "clear-headers: use a sign-in for this server from now on")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		c := keyChange{path: *path, state: *state, server: args[1], clears: args[0] == "clear-headers", signIn: *signIn}
		if !c.clears {
			if len(args) != 3 || *stdin == (*env != "") || *signIn {
				return usagef("set-header needs a header name, and either --value-stdin or --from-env")
			}
			c.header, c.confirmed = args[2], slices.Contains(splitList(*confirm), "sign-in")
		} else if len(args) != 2 || *stdin || *env != "" || *confirm != "" {
			return usagef("clear-headers needs only the name of the server")
		}
		// Look first, so that nobody types a key for a server that cannot take it.
		m, _, err := c.load()
		if err != nil {
			return err
		}
		value := ""
		if c.asked = m.Servers[c.server]; !c.clears {
			if value, err = readKey(*stdin, *env, fmt.Sprintf("Key for the header %s of %s (it stays hidden): ", c.header, c.server)); err != nil {
				return err
			}
		}
		text, err := c.run(value)
		if err != nil {
			return err
		}
		tellService(*path, *state)
		if *asJSON {
			return printJSON(map[string]any{"success": true, "server": c.server})
		}
		fmt.Println(cleanLines(text))
		return nil
	}
}

// keyWords stand in front of a key in many headers. Alone, none of them is a key.
var keyWords = []string{"Bearer", "Basic", "Token"}

// readKey reads a key that is one line, from an environment variable when there is a name for one.
// Else it asks for it in a terminal. Only with stdin it also takes it from another program.
func readKey(stdin bool, env, question string) (value string, err error) {
	if env == "" {
		value, err = ask(question, false)
		if errors.Is(err, errNoTerminal) && !stdin {
			err = errors.New("there is no terminal to ask for the key. Another program can give it on standard input, with --value-stdin")
		} else if errors.Is(err, errNoTerminal) {
			var raw []byte
			raw, err = io.ReadAll(os.Stdin)
			value = string(raw)
		}
		value = strings.TrimSuffix(strings.TrimSuffix(value, "\n"), "\r")
	} else if v, set := os.LookupEnv(env); set {
		value = v
	} else {
		err = fmt.Errorf("the environment variable %s is not set", env)
	}
	words := strings.Fields(value)
	switch {
	case err != nil:
	case len(words) == 0, strings.ContainsAny(value, "\r\n"):
		err = errors.New("the key must be one line that is not empty")
	case len(words) == 1 && slices.ContainsFunc(keyWords, func(word string) bool { return strings.EqualFold(word, words[0]) }):
		err = fmt.Errorf("there is no key behind the word %s. If the key comes from a variable, that variable is empty", words[0])
	}
	return value, err
}

var errNoTerminal = errors.New("standard input is not a terminal")

// ask asks for one line in a terminal, which shows the typing only when it is no secret.
func ask(question string, shown bool) (string, error) {
	// From here on, Ctrl-C must not end the command before the terminal shows the typing again.
	stopped, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	setting := "-echo"
	if shown {
		setting = "echo"
	}
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 || stty(setting) != nil {
		return "", errNoTerminal
	}
	defer func() {
		_ = stty("echo")
		if !shown || stopped.Err() != nil { // the terminal did not show the Enter key
			warn("\n")
		}
	}()
	warn("%s", question)
	typed := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		typed <- line
	}()
	select {
	case line := <-typed:
		return line, nil
	case <-stopped.Done():
		return "", errors.New("stopped, and nothing changed")
	}
}

// stty changes the terminal on standard input. It fails when that is something else.
func stty(setting string) error {
	cmd := exec.Command("stty", setting)
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

// load reads the settings and the keys, and checks that the server can have the change.
func (c keyChange) load() (*manifest.Manifest, *oauth.Store, error) {
	m, err := loadServer(c.path, c.server)
	if err != nil {
		return nil, nil, err
	}
	store, err := openKeyStore(c.state)
	if err != nil {
		return nil, nil, err
	}
	srv := m.Servers[c.server]
	if text, kept := store.GetHeader(beforeRef(c.server), srv.URL); kept && srv.BeforeKey == nil && srv.EffectiveAuthTier() == "vaulted_header" {
		if err := json.Unmarshal([]byte(text), &srv.BeforeKey); err != nil {
			return nil, nil, err
		}
		m.Servers[c.server] = srv
	}
	_, signedIn := store.Get(srv.EffectiveBrokerID(c.server), srv.URL)
	switch {
	case srv.Transport != "http":
		err = fmt.Errorf("%s runs on this computer. Only a remote server takes a header", c.server)
	case c.clears: // the rest is about a new key
	case !headerName.MatchString(c.header) || holdsKey(c.header):
		err = usagef("set-header takes only the name of the header, such as X-Api-Key. MCPScope asks for the key itself")
	case manifest.IsForbiddenUpstreamHeader(c.header):
		err = fmt.Errorf("the header %q belongs to the protocol, so MCPScope cannot set it", c.header)
	case !c.confirmed && srv.EffectiveAuthTier() == "broker" && (signedIn || srv.OAuth != nil):
		err = fmt.Errorf("%s uses a sign-in, and a key would take its place for all your agents. To do that, add --confirm sign-in. To go back later: mcpscope vault clear-headers %s", c.server, c.server)
	default:
		err = store.CanSave()
	}
	return m, store, err
}

// beforeRef names the copy of BeforeKey in the key store. Version 0.3 drops that from the settings each time it saves them,
// because it does not know it, but it keeps every record of the key store. No header has a name with a dot.
func beforeRef(server string) string { return manifest.VaultedHeaderPrefix + server + "/before.key" }

// openKeyStore opens the encrypted file with the sign-ins and the keys.
func openKeyStore(stateDir string) (*oauth.Store, error) {
	store, err := oauth.NewStore(stateDir)
	if err != nil {
		return nil, fmt.Errorf("MCPScope cannot open its encrypted key store, so nothing changed: %w", err)
	}
	return store, nil
}

// run makes the change and returns the text for the person who asked for it.
func (c keyChange) run(value string) (text string, err error) {
	err = manifest.WithLock(c.path, func() error {
		m, store, err := c.load()
		if err != nil {
			return err
		}
		if c.clears {
			text, err = c.clear(m, store)
			return err
		}
		text, err = c.set(m, store, value)
		return err
	})
	return text, err
}

func (c keyChange) set(m *manifest.Manifest, store *oauth.Store, value string) (string, error) {
	old, ref := m.Servers[c.server], onboard.HeaderRef(c.server, c.header)
	// Another program can put another server in this place while the question is open. The key is not for that one.
	if !sameServer(old, c.asked) {
		return "", fmt.Errorf("%s got another address in the meantime, %s in place of %s, so nothing changed. If the key is for the new one, run the command again",
			c.server, failure.Address(old.URL), failure.Address(c.asked.URL))
	}
	srv := old
	// A server that came with a key has nothing from before it, and all its headers belong together.
	if old.EffectiveAuthTier() != "vaulted_header" || old.BeforeKey == nil && !hasKey(store, old) {
		srv.BeforeKey = &manifest.AuthSettings{AuthTier: old.AuthTier, OAuth: old.OAuth, Headers: old.Headers}
	}
	srv.AuthTier, srv.OAuth, srv.Headers = "vaulted_header", nil, map[string]string{c.header: ref}
	var superseded []string
	for k, v := range old.Headers {
		switch {
		case !strings.EqualFold(k, c.header) && v == ref:
			return "", fmt.Errorf("the header %q is too similar to %q, which has its own key", c.header, k)
		case !strings.EqualFold(k, c.header):
			srv.Headers[k] = v
		case strings.HasPrefix(v, manifest.VaultedHeaderPrefix) && v != ref:
			superseded = append(superseded, v)
		}
	}
	others := ""
	superseded = slices.DeleteFunc(superseded, func(ref string) bool {
		users := c.keyUsers(m, ref)
		if _, stored := store.GetHeader(ref, srv.URL); stored && len(users) > 0 {
			others = fmt.Sprintf("\nThe old key stays, because %s it too.", theyUse(users))
		}
		return len(users) > 0
	})
	if users := c.keyUsers(m, ref); len(users) > 0 {
		others += fmt.Sprintf("\nFrom now on, %s the new key too.", theyUse(users))
	}
	m.Servers[c.server] = srv
	if err := m.Validate(); err != nil {
		return "", err
	}
	err := store.WithWriteLock(func(w *oauth.Writer) error {
		if srv.BeforeKey != nil {
			before, err := json.Marshal(srv.BeforeKey)
			if err = errors.Join(err, w.PutHeader(beforeRef(c.server), srv.URL, string(before))); err != nil {
				return err
			}
		}
		if err := w.SetHeaderAndSave(ref, srv.URL, value, func() error { return manifest.Save(c.path, m) }); err != nil {
			return err
		}
		for _, old := range superseded {
			_ = w.DeleteHeader(old, srv.URL)
		}
		return nil
	})
	next := "Agents use it from now on."
	if idle := unused(c.server, "", pausedOnDisk(c.state, srv.EffectiveBrokerID(c.server)), isOn(m, c.server)); idle != "" {
		next = idle
	} else if !old.UsesDaemonProxy() { // so far, each agent connected to it by itself
		next = "Agents use it after: mcpscope render"
	}
	return fmt.Sprintf("Stored the %s header of %s in the encrypted vault. %s%s", c.header, c.server, next, others), err
}

// clear takes the keys away and puts back what the first of them replaced.
func (c keyChange) clear(m *manifest.Manifest, store *oauth.Store) (string, error) {
	old := m.Servers[c.server]
	srv := old
	srv.BeforeKey = nil
	if before := old.BeforeKey; before != nil && old.EffectiveAuthTier() == "vaulted_header" {
		srv.AuthTier, srv.OAuth, srv.Headers = before.AuthTier, before.OAuth, before.Headers
	}
	if c.signIn && srv.EffectiveAuthTier() == "vaulted_header" {
		srv.AuthTier, srv.Headers = "broker", maps.Clone(srv.Headers) // old still says which keys go away
		maps.DeleteFunc(srv.Headers, func(_, v string) bool { return strings.HasPrefix(v, manifest.VaultedHeaderPrefix) })
	}
	users, err := c.sharedKeys(m, store, srv)
	if err != nil {
		return "", err
	}
	own := c.ownKeys(m)
	done, changed := "Removed the stored keys of "+c.server, !reflect.DeepEqual(srv, old)
	switch stored := store.Has(own); {
	case stored && len(users) > 0:
		done += fmt.Sprintf(", but not the one that %s too", theyUse(users))
	case stored:
	case len(users) > 0:
		done = fmt.Sprintf("%s does not use its stored key any more, but %s it", c.server, theyUse(users))
	case changed:
		done = c.server + " had no stored key"
	default:
		return c.server + " has no stored key.", nil
	}
	m.Servers[c.server] = srv
	for _, repo := range m.Repos {
		if t := repo.Servers[c.server]; t.EffectiveExposure() == "gateway" && !srv.UsesDaemonProxy() {
			t.Exposure = "" // the service has nothing to offer there any more
			repo.Servers[c.server] = t
		}
	}
	// The keys go first. So a run that ends between the two files leaves no key behind that the settings do not name.
	err = store.WithWriteLock(func(w *oauth.Writer) error {
		var gone []oauth.TokenRecord
		err := w.Swap(func(rec oauth.TokenRecord) bool {
			if own(rec) {
				gone = append(gone, rec)
			}
			return own(rec)
		}, nil)
		if err != nil || !changed {
			return err
		}
		if err = manifest.Save(c.path, m); err == nil {
			_ = w.DeleteHeader(beforeRef(c.server), srv.URL) // without a key, nobody asks for it
			return nil
		}
		if back := w.Swap(func(oauth.TokenRecord) bool { return false }, gone); back != nil {
			return fmt.Errorf("%w. The stored keys of %s are gone already, and they could not come back: %w. Run the command again", err, c.server, back)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return done + ". " + c.withoutKey(srv, store), nil
}

// ownKeys finds the stored keys of the server that no other one uses.
func (c keyChange) ownKeys(m *manifest.Manifest) func(oauth.TokenRecord) bool {
	srv, own := m.Servers[c.server], map[string]bool{}
	for _, ref := range srv.Headers {
		own[oauth.BindingKey(oauth.HeaderServerID(ref), srv.URL)] = len(c.keyUsers(m, ref)) == 0
	}
	return func(rec oauth.TokenRecord) bool { return own[oauth.BindingKey(rec.ServerID, rec.UpstreamURL)] }
}

// sharedKeys returns the other servers that use a stored key of this one. It fails when next, the server after the
// change, would still have such a key.
func (c keyChange) sharedKeys(m *manifest.Manifest, store *oauth.Store, next manifest.ServerConfig) (names []string, err error) {
	srv := m.Servers[c.server]
	for _, header := range slices.Sorted(maps.Keys(srv.Headers)) {
		ref := srv.Headers[header]
		users := c.keyUsers(m, ref)
		if _, stored := store.GetHeader(ref, srv.URL); !stored || len(users) == 0 {
			continue
		}
		if slices.Contains(slices.Collect(maps.Values(next.Headers)), ref) {
			return nil, fmt.Errorf("nothing changed, because %s the same stored key. Give %s one of its own first: mcpscope vault set-header %s %s --value-stdin. If %s has a sign-in page, use that instead: mcpscope vault clear-headers %s --sign-in",
				theyUse(users), users[0], users[0], header, c.server, c.server)
		}
		names = append(names, users...)
	}
	return slices.Compact(slices.Sorted(slices.Values(names))), nil
}

// keyUsers returns the other servers that send this key to the same address. Two servers have one key only when a
// person wrote that into the settings.
func (c keyChange) keyUsers(m *manifest.Manifest, ref string) (names []string) {
	for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
		srv := m.Servers[name]
		if name != c.server && sameServer(srv, m.Servers[c.server]) && slices.Contains(slices.Collect(maps.Values(srv.Headers)), ref) {
			names = append(names, name)
		}
	}
	return names
}

// theyUse returns the start of a sentence, such as "sentry-eu uses".
func theyUse(names []string) string {
	return inWords(names) + " " + oneOrMany(names, "uses", "use")
}

// hasKey reports whether the key store has a key of a server.
func hasKey(store *oauth.Store, srv manifest.ServerConfig) bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(srv.Headers)), func(ref string) bool {
		_, stored := store.GetHeader(ref, srv.URL)
		return stored
	})
}

// withoutKey says how agents get to a server that lost its keys.
func (c keyChange) withoutKey(srv manifest.ServerConfig, store *oauth.Store) string {
	switch srv.EffectiveAuthTier() {
	case "vaulted_header":
		var again []string
		for _, header := range slices.Sorted(maps.Keys(srv.Headers)) {
			if strings.HasPrefix(srv.Headers[header], manifest.VaultedHeaderPrefix) {
				again = append(again, fmt.Sprintf("mcpscope vault set-header %s %s --value-stdin", c.server, header))
			}
		}
		return fmt.Sprintf("It needs %s%s\nIf it has a sign-in page, use that instead: mcpscope vault clear-headers %s --sign-in",
			oneOrMany(again, "a new one: ", "new ones:\n  "), strings.Join(again, "\n  "), c.server)
	case "broker":
		if _, signedIn := store.Get(srv.EffectiveBrokerID(c.server), srv.URL); signedIn {
			return "It uses your sign-in again."
		}
		return "If it needs a sign-in: mcpscope login " + c.server
	}
	return "Each agent connects to it by itself again. Update the config files with: mcpscope render"
}
