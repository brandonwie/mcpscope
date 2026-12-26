package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/onboard"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

// addition is a server that comes into MCPScope.
type addition struct {
	path, state string
	name        string
	header      string // a remote server uses a key in this header
	srv         manifest.ServerConfig
	paused      bool // it gets a pause that MCPScope remembers for this name
}

const addForm = "add takes a name and an address, or a name, two dashes and a command"

func setupAdd(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	state := stateDirFlag(fs)
	header := fs.String("key-header", "", "remote server: use a key in this `header` in place of a sign-in, and ask for the key")
	stdin := fs.Bool("value-stdin", false, "remote server: read the key from standard input")
	var env repeated
	fs.Var(&env, "env", "local server: set an environment `variable`, as NAME=VALUE; use the flag again for more of them")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		if err := checkNewName(args[0]); err != nil {
			return err
		}
		var command []string
		local := slices.Contains(args, "--")
		if i := slices.Index(args, "--"); local {
			args, command = args[:i], args[i+1:]
		} else if len(args) > 1 && !strings.HasPrefix(args[1], "-") && !strings.Contains(args[1], "://") {
			return usagef("the address of a remote server starts with https://. A local server has a command in its place, behind two dashes: mcpscope add <name> -- <command>")
		}
		// The flags of this command can also stand behind the name.
		err := parseFlags(fs, reorderFlags(args, valueFlags(fs)))
		if errors.Is(err, flag.ErrHelp) {
			c, _ := findCommand("add")
			return c.printHelp()
		} else if err != nil {
			return err
		}
		a := addition{path: *path, state: *state, name: fs.Arg(0), header: *header}
		switch {
		case local && fs.NArg() > 1, !local && fs.NArg() > 2: // it can be a key, so the error does not repeat it
			return usagef("there is a word too much. " + addForm)
		case !local && fs.NArg() < 2:
			return usagef(addForm)
		case local && (*header != "" || *stdin):
			return usagef("--key-header is for a remote server. A local one gets a key from its environment")
		case !local && len(env) > 0:
			return usagef("--env is for a local server, whose command stands behind two dashes")
		case *stdin && *header == "":
			return usagef("--value-stdin gives the key for --key-header")
		case local:
			a.srv, err = localServer(command, env)
		default:
			a.srv, err = remoteServer(a.name, fs.Arg(1), *header)
		}
		if err != nil {
			return err
		}
		return a.run(*stdin, *asJSON)
	}
}

// repeated collects the values of a flag that can come more than once. It refuses none, because the
// flag package would repeat a wrong one in its error, and it can hold a key.
type repeated []string

func (r *repeated) String() string     { return strings.Join(*r, " ") }
func (r *repeated) Set(s string) error { *r = append(*r, s); return nil }

var (
	serverName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	headerName   = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func checkNewName(name string) error {
	switch {
	case strings.Contains(name, "://"):
		return usagef("the name of the server comes first, and then its address")
	case !serverName.MatchString(name):
		return usagef("a name has letters, digits, dots, dashes and underscores, and it starts with a letter or a digit")
	case name == manifest.GatewayServerName:
		return usagef("MCPScope needs the name %s for itself. Choose another one", name)
	case holdsKey(name):
		return usagef("the name looks like a key. Choose another one")
	}
	return nil
}

// holdsKey reports text that looks like a key. An error about it never repeats the text.
func holdsKey(text string) bool {
	_, found := manifest.RedactText(text)
	return found || manifest.CheckNoSecrets(text) != nil
}

func remoteServer(name, address, header string) (manifest.ServerConfig, error) {
	srv := manifest.ServerConfig{Transport: "http", URL: address, BrokerID: name, AuthTier: "broker"}
	u, err := url.Parse(address)
	switch {
	case holdsKey(address), err == nil && u.User != nil:
		return srv, usagef("the address contains what looks like a key. Leave it out and name the header for it: mcpscope add %s <address> --key-header <header>. MCPScope then asks for the key and encrypts it", name)
	case err != nil, u.Fragment != "", manifest.ValidateURL(address, false) != nil:
		return srv, usagef("MCPScope cannot use this address. It has to start with https://, and only a server on this computer can have http://, such as http://127.0.0.1:3000/mcp")
	case header == "":
		return srv, nil
	case !headerName.MatchString(header), holdsKey(header):
		return srv, usagef("--key-header takes only the name of the header, such as X-Api-Key. MCPScope asks for the key itself")
	case manifest.IsForbiddenUpstreamHeader(header):
		return srv, usagef("the header %q belongs to the protocol, so MCPScope cannot set it", header)
	}
	srv.AuthTier, srv.Headers = "vaulted_header", map[string]string{header: onboard.HeaderRef(name, header)}
	return srv, nil
}

func localServer(command []string, env repeated) (manifest.ServerConfig, error) {
	srv := manifest.ServerConfig{Transport: "stdio"}
	if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
		return srv, usagef("the command of the server is missing behind the two dashes")
	}
	const instead = "looks like a key. Write ${NAME} in its place, in a shell with single quotes around it, and set that variable where your agents start"
	if _, _, found := manifest.RedactCommand(command[0], command[1:]); found || slices.ContainsFunc(command, holdsKey) {
		return srv, usagef("something in the command %s", instead)
	}
	srv.Command = manifest.ContractHome(command[0])
	for _, arg := range command[1:] {
		srv.Args = append(srv.Args, manifest.ContractHome(arg))
	}
	for _, pair := range env {
		name, value, ok := strings.Cut(pair, "=")
		if !ok || !variableName.MatchString(name) || holdsKey(name) {
			return srv, usagef("--env takes a name and a value, such as --env LOG_LEVEL=debug")
		}
		// A command knows more names that mean a key, such as PGPASSWORD, than the settings refuse.
		if _, _, found := manifest.RedactCommand("env", []string{pair}); found || holdsKey(pair) || manifest.CheckNoSecretsKeyValue(name, value) != nil {
			return srv, usagef("the value of %s %s", name, instead)
		}
		if srv.Env == nil {
			srv.Env = map[string]string{}
		}
		srv.Env[name] = manifest.ContractHome(value)
	}
	return srv, nil
}

// putInto puts the new server into the settings, or says what is in its way.
func (a addition) putInto(m *manifest.Manifest) error {
	if old, taken := m.Servers[a.name]; taken {
		what, _ := manifest.RedactText(old.URL) // from a time when an address could have a key
		if old.Transport == "stdio" {
			what = "a local server"
		}
		return fmt.Errorf("%s is already in MCPScope (%s). Choose another name, or take that one out first with: mcpscope remove %s", a.name, what, a.name)
	}
	if other := catalogName(m, a.name); other != a.name {
		return fmt.Errorf("the name %s is taken, because MCPScope uses it in the address of %s. Choose another one", a.name, other)
	}
	if _, own := m.IsBrokerEndpoint(a.srv.URL); own {
		return usagef("this is an address of MCPScope. Take the address of the server itself")
	}
	m.Servers[a.name] = a.srv
	if users := (keyChange{server: a.name}).keyUsers(m, a.srv.Headers[a.header]); a.header != "" && len(users) > 0 {
		return fmt.Errorf("the name %s is taken, because the key of %s is stored under it. Choose another one", a.name, inWords(users))
	}
	if err := m.Validate(); err != nil {
		for _, name := range slices.Sorted(maps.Keys(a.srv.Env)) {
			if strings.Contains(err.Error(), ".env."+name+": use $HOME") {
				return fmt.Errorf("the value of %s has the path of a home folder behind other text. Write ${HOME} in place of that folder, in a shell with single quotes around it", name)
			}
		}
		if strings.Contains(err.Error(), "home path") {
			return errors.New("a word of the command has the path of a home folder behind other text. The settings can hold such a path only as a word of its own, such as --dir ~/notes in place of --dir=~/notes")
		}
		return err
	}
	return nil
}

// settings returns the settings with the new server in them. There can be none before it.
func (a addition) settings() (*manifest.Manifest, error) {
	if err := checkOldHome(a.path); err != nil {
		return nil, err
	}
	m, err := loadOrNew(a.path)
	if err != nil {
		return nil, err
	}
	return m, a.putInto(m)
}

func (a addition) run(stdin, asJSON bool) error {
	// Look first, so that nobody types a key for a server that cannot come.
	if _, err := a.settings(); err != nil {
		return err
	}
	key := ""
	if a.header != "" {
		store, err := openKeyStore(a.state)
		if err == nil {
			err = store.CanSave()
		}
		if err == nil {
			key, err = readKey(stdin, "", fmt.Sprintf("Key for the header %s of %s (it stays hidden): ", a.header, a.name))
		}
		if err != nil {
			return err
		}
	}
	if err := manifest.WithLock(a.path, func() error { return a.save(key) }); err != nil {
		return err
	}
	timedOut := tellService(a.path, a.state)
	if asJSON {
		return printJSON(map[string]string{"server": a.name, "transport": a.srv.Transport, "auth_tier": a.srv.EffectiveAuthTier()})
	}
	a.print(key, timedOut)
	return nil
}

func (a *addition) save(key string) error {
	m, err := a.settings()
	if err != nil {
		return err
	}
	if a.header == "" {
		return a.publish(func() error { return manifest.Save(a.path, m) })
	}
	store, err := openKeyStore(a.state)
	if err != nil {
		return err
	}
	return a.publish(func() error {
		return store.WithWriteLock(func(w *oauth.Writer) error {
			if err := w.DeleteHeader(manifest.BeforeKeyRef(a.name), a.srv.URL); err != nil { // of an earlier server with this name
				return err
			}
			return w.SetHeaderAndSave(a.srv.Headers[a.header], a.srv.URL, key, func() error { return manifest.Save(a.path, m) })
		})
	})
}

// publish saves the new server. The service remembers a pause by the name of the server, so the pause of an
// earlier one with this name ends first. From then on, everybody can see the new one and pause it.
func (a *addition) publish(save func() error) error {
	ended := false
	if pausedOnDisk(a.state, a.name) {
		ended, a.paused = a.endOldPause()
	}
	err := save()
	if err != nil && ended {
		err = fmt.Errorf("%w. The pause of an earlier server named %s is gone now. If you bring that server back, pause it again with: mcpscope pause %s", err, a.name, a.name)
	}
	return err
}

// endOldPause reports whether the pause ended, and else whether the new server gets it. The service can use other
// settings than these, and a server that it has there under this name is alive. Such a one keeps its pause.
func (a addition) endOldPause() (ended, stays bool) {
	bc, err := serviceOf(a.path, a.state)
	if err != nil || signOfLife(bc) != nil { // one that hangs would end the pause later, and nobody would know
		return false, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	alive, err := stateOf(ctx, bc, a.name)
	if alive.ID != "" {
		return false, false
	}
	if err == nil {
		err = bc.EnableServer(ctx, a.name)
	}
	return err == nil, err != nil
}

func (a addition) print(key string, timedOut bool) {
	with := ""
	if key != "" {
		with = ". Its key is in the encrypted vault"
	}
	say("Added %s%s. It is off in every repository.\n", a.name, with)
	if strings.EqualFold(a.header, "Authorization") && !strings.Contains(key, " ") {
		say("  The header goes out exactly as you typed it. Most servers want the word Bearer and a space in front of the key.\n  To store it again: mcpscope vault set-header %s %s --value-stdin\n", a.name, a.header)
	}
	var unset []string
	_, _, _ = stdio.FillIn(append([]string{a.srv.Command}, a.srv.Args...), a.srv.Env, func(name string) (string, bool) {
		value, set := os.LookupEnv(name)
		if !set && !slices.Contains(unset, name) {
			unset = append(unset, name)
		}
		return value, true
	})
	if len(unset) > 0 {
		say("  %s %s not set in this shell. %s needs %s where your agents start.\n", inWords(unset), oneOrMany(unset, "is", "are"), a.name, oneOrMany(unset, "it", "them"))
	}
	if a.paused {
		say("  It is paused, because MCPScope remembers a pause for this name. Allow it with: mcpscope resume %s\n", a.name)
	}
	if timedOut {
		say("The service did not answer. Check it with: mcpscope service status\n")
		return
	}
	if a.srv.EffectiveAuthTier() == "broker" {
		if !a.needsNoSignIn() {
			say("Sign in with: mcpscope login %s\nThen turn it on in a repository with: mcpscope on %s\n", a.name, a.name)
			return
		}
		say("It needs no sign-in.\n")
	}
	say("Turn it on in a repository with: mcpscope on %s\n", a.name)
}

// needsNoSignIn reports that the service got the tools of the new server without one. In other settings, the service
// can have another server under this name.
func (a addition) needsNoSignIn() bool {
	bc, err := serviceOf(a.path, a.state)
	if err != nil {
		return false
	}
	st := answerOf(context.Background(), bc, a.name)
	return st.AccountStatus == "none" && sameServer(manifest.ServerConfig{Transport: "http", URL: st.URL}, a.srv)
}
