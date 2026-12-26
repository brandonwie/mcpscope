package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

var plainServerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// sshPatience is how long the words of ssh wait for its end. It is a variable for the test.
var sshPatience = 2 * time.Second

// sshWords keeps what ssh prints, so that an error can say it. When ssh takes longer, a person has to see it
// at once: it can be a link that allows this connection, or the request to touch a key.
type sshWords struct {
	sync.Mutex
	text        strings.Builder
	shown, over bool
}

func (w *sshWords) Write(text []byte) (int, error) {
	w.Lock()
	defer w.Unlock()
	if w.shown {
		return os.Stderr.Write(text)
	}
	return w.text.Write(text)
}

func (w *sshWords) show() {
	w.Lock()
	defer w.Unlock()
	if !w.over {
		w.shown = true
		_, _ = os.Stderr.WriteString(w.text.String())
	}
}

// unseen returns, after the end of ssh, what nobody saw yet.
func (w *sshWords) unseen() string {
	w.Lock()
	defer w.Unlock()
	if w.over = true; w.shown {
		return ""
	}
	return w.text.String()
}

// loginOverSSH signs in the service on another host with this computer's browser.
// The OAuth callback listens only on that host's loopback, so the callback port
// is forwarded until the host reports that it is signed in.
func loginOverSSH(host, server string, noBrowser, asJSON bool, poll time.Duration) error {
	if strings.HasPrefix(host, "-") || !plainServerName.MatchString(server) {
		return fmt.Errorf("invalid host %q or server %q", host, server)
	}
	var lost error // ssh cannot connect, so each other call would only wait again
	remote := func(command string, out any) error {
		if lost != nil {
			return lost
		}
		var said sshWords
		cmd := exec.Command("ssh", host, `PATH="$HOME/.local/bin:$PATH" mcpscope `+command+" --json")
		cmd.Stderr = &said
		defer time.AfterFunc(sshPatience, said.show).Stop()
		raw, err := cmd.Output()
		if words := said.unseen(); err != nil {
			if err = remoteError(host, words, err); cmd.ProcessState.ExitCode() == noConnection {
				lost = err
			}
			return err
		}
		if json.Unmarshal(raw, out) != nil {
			return fmt.Errorf("the answer of %s is not from mcpscope. Look what its shell prints with: ssh %s true", host, host)
		}
		return nil
	}
	there, names := remoteStatus(server, remote)
	id := there.ID
	if !plainServerName.MatchString(id) {
		return fmt.Errorf("%s has the ID %q for %s, which is not a plain name", host, id, server)
	}
	signedIn := func() (bool, error) {
		var st struct {
			Reachable bool                  `json:"reachable"`
			Servers   []broker.ServerStatus `json:"servers"`
		}
		if err := remote("broker status", &st); err != nil {
			return false, err
		}
		if !st.Reachable {
			return false, fmt.Errorf("the MCPScope service on %s is not running. See there how to start it with: mcpscope service status", host)
		}
		var ids []string
		for _, s := range st.Servers {
			if s.ID == id {
				return s.EffectiveOAuthStatus() == "authenticated", nil
			}
			ids = append(ids, s.ID)
		}
		if len(names) == 0 {
			names = ids
		}
		return false, fmt.Errorf("the service on %s has no server %q. It has: %s", host, server, join(names))
	}
	if done, err := signedIn(); err != nil {
		return err
	} else if done {
		return fmt.Errorf("%s is already signed in to %s", host, server)
	}

	var login struct {
		oauth.LoginStartResult
		SignIn      string               `json:"sign_in,omitempty"`
		RefusedCall *failure.RefusedCall `json:"refused_call,omitempty"`
	}
	if err := remote("broker login "+there.word+" --no-browser", &login); err != nil {
		return err
	}
	if login.SignIn == "not_needed" {
		if asJSON {
			return printJSON(struct {
				Server      string               `json:"server"`
				SignIn      string               `json:"sign_in"`
				RefusedCall *failure.RefusedCall `json:"refused_call,omitempty"`
			}{id, login.SignIn, login.RefusedCall})
		}
		where := " on " + host
		say("%s\n", signInNotNeeded(server, where, login.RefusedCall, unused(server, where, there.Paused, len(there.UsedBy) > 0)))
		return nil
	}
	callback, err := url.Parse(login.RedirectURI)
	if err != nil || callback.Port() == "" || !strings.HasPrefix(login.AuthURL, "https://") {
		return fmt.Errorf("unexpected sign-in response from %s", host)
	}
	port := callback.Port()
	probe, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return fmt.Errorf("another program on this computer uses port %s, which the sign-in needs. Try again, or quit that program", port)
	}
	_ = probe.Close()

	// A signal ends this command, and the tunnel must not outlive it.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	tunnel := exec.CommandContext(ctx, "ssh", "-N", "-o", "ExitOnForwardFailure=yes", "-o", "ControlPath=none", "-L", port+":127.0.0.1:"+port, host)
	tunnel.Stderr = os.Stderr
	if err := tunnel.Start(); err != nil {
		return err
	}
	closed := make(chan error, 1)
	go func() { closed <- tunnel.Wait() }()
	defer func() {
		stop()
		_ = tunnel.Process.Kill()
	}()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if conn, err := net.Dial("tcp", "127.0.0.1:"+port); err == nil {
			_ = conn.Close()
			break
		}
		select {
		case err := <-closed:
			return fmt.Errorf("port forwarding to %s failed: %v", host, err)
		default:
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("port forwarding to %s did not start", host)
		}
	}

	login.BrowserOpened = !noBrowser && oauth.OpenBrowser(login.AuthURL) == nil
	switch {
	case asJSON: // now, because a program needs the link before the sign-in is done
		if err := printJSON(login); err != nil {
			return err
		}
	case login.BrowserOpened:
		say("Sign in to %s for %s in your browser. If no page opens, use this link:\n%s\n", server, host, login.AuthURL)
	default:
		say("Open this link to sign in to %s for %s:\n%s\n", server, host, login.AuthURL)
	}
	for deadline := time.Now().Add(5 * time.Minute); time.Now().Before(deadline); {
		select {
		case <-ctx.Done():
			return errors.New("sign-in cancelled")
		case err := <-closed:
			return fmt.Errorf("port forwarding to %s stopped: %v", host, err)
		case <-time.After(poll):
		}
		if done, err := signedIn(); err != nil {
			return err
		} else if done {
			if !asJSON {
				say("%s is signed in to %s\n", host, server)
			}
			return nil
		}
	}
	return errors.New("no sign-in within 5 minutes; run the command again")
}

// noConnection is how ssh ends when it cannot connect.
const noConnection = 255

// remoteError says why a command on another computer failed. A shell ends with 127 when it does not find
// the command. A greeting can stand before the words of mcpscope. said is empty when a person has seen the
// words already.
func remoteError(host, said string, err error) error {
	said = strings.TrimSpace(said)
	var exit *exec.ExitError
	switch _, words, ok := strings.Cut(said, "mcpscope: "); {
	case !errors.As(err, &exit):
		return fmt.Errorf("this computer could not run ssh: %w", err)
	case exit.ExitCode() == 127:
		return fmt.Errorf("%s has no mcpscope command. Install MCPScope there first", host)
	case exit.ExitCode() == noConnection && said == "":
		return fmt.Errorf("ssh could not connect to %s. Try it with: ssh %s", host, host)
	case exit.ExitCode() == noConnection:
		return fmt.Errorf("ssh could not connect to %s: %s\nTry it with: ssh %s", host, said, host)
	case ok:
		return fmt.Errorf("%s says: %s", host, words)
	}
	return fmt.Errorf("mcpscope failed on %s: %s", host, cmp.Or(said, err.Error()))
}

// serverThere is what the status of another computer says about a server.
type serverThere struct {
	Name   string   `json:"name"`
	ID     string   `json:"broker_id"`
	Paused bool     `json:"killed"`
	UsedBy []string `json:"used_by"`

	word string // that `broker login` there takes for it
}

// remoteStatus asks another computer for a server, and for the names of all its servers.
// An old version there may not answer that. Then the name has to be the ID. Version 0.3 signs in only by the ID.
// Since version 0.4 a name comes first, and the ID can be the name of another server.
func remoteStatus(server string, remote func(command string, out any) error) (there serverThere, names []string) {
	var st struct {
		Version string        `json:"cli_version"` // since version 0.4
		Catalog []serverThere `json:"catalog"`
	}
	if remote("status", &st) == nil {
		for _, s := range st.Catalog {
			if names = append(names, s.Name); s.Name == server {
				there = s
			}
		}
	}
	there.ID = cmp.Or(there.ID, server)
	if there.word = there.ID; st.Version != "" {
		there.word = server
	}
	return there, names
}
