package main

import (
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
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

var plainServerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// loginOverSSH signs in the service on another host with this computer's browser.
// The OAuth callback listens only on that host's loopback, so the callback port
// is forwarded until the host reports that it is signed in.
func loginOverSSH(host, server string, poll time.Duration) error {
	if strings.HasPrefix(host, "-") || !plainServerName.MatchString(server) {
		return fmt.Errorf("invalid host %q or server %q", host, server)
	}
	remote := func(command string, out any) error {
		cmd := exec.Command("ssh", host, `PATH="$HOME/.local/bin:$PATH" mcpscope broker `+command+" --json")
		cmd.Stderr = os.Stderr
		raw, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("mcpscope broker %s on %s: %w", command, host, err)
		}
		return json.Unmarshal(raw, out)
	}
	signedIn := func() (bool, error) {
		var st struct {
			Reachable bool                  `json:"reachable"`
			Servers   []broker.ServerStatus `json:"servers"`
		}
		if err := remote("status", &st); err != nil {
			return false, err
		}
		if !st.Reachable {
			return false, fmt.Errorf("the MCPScope service on %s is not running", host)
		}
		var known []string
		for _, s := range st.Servers {
			if s.ID == server {
				return s.EffectiveOAuthStatus() == "authenticated", nil
			}
			known = append(known, s.ID)
		}
		return false, fmt.Errorf("the service on %s has no server %q. It has: %s", host, server, join(known))
	}
	if done, err := signedIn(); err != nil {
		return err
	} else if done {
		return fmt.Errorf("%s is already signed in to %s", host, server)
	}

	var login oauth.LoginStartResult
	if err := remote("login "+server+" --no-browser", &login); err != nil {
		return err
	}
	callback, err := url.Parse(login.RedirectURI)
	if err != nil || callback.Port() == "" || !strings.HasPrefix(login.AuthURL, "https://") {
		return fmt.Errorf("unexpected sign-in response from %s", host)
	}
	port := callback.Port()
	probe, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return fmt.Errorf("port %s is in use on this computer: %w", port, err)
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

	fmt.Printf("Sign in to %s for %s in your browser. If no page opens, use this link:\n%s\n", server, host, login.AuthURL)
	_ = oauth.OpenBrowser(login.AuthURL)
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
			fmt.Printf("%s is signed in to %s\n", host, server)
			return nil
		}
	}
	return errors.New("no sign-in within 5 minutes; run the command again")
}
