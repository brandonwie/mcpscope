package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

func noBrowserFlag(fs *flag.FlagSet) *bool {
	return fs.Bool("no-browser", false, "print the sign-in link instead of opening the browser")
}

func sshFlag(fs *flag.FlagSet) *string {
	return fs.String("ssh", "", "sign in the service on this SSH `host`, with the browser of this computer")
}

func setupLogin(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	noBrowser := noBrowserFlag(fs)
	sshHost := sshFlag(fs)
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		if *sshHost != "" { // the other computer has its own list of servers
			return loginOverSSH(*sshHost, args[0], *noBrowser, *asJSON, 3*time.Second)
		}
		id, err := accountID(*path, args[0])
		if err != nil {
			return err
		}
		return login(*path, id, *noBrowser, *asJSON)
	}
}

func setupLogout(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		id, err := accountID(*path, args[0])
		if err != nil {
			return err
		}
		return logout(*path, id, *asJSON)
	}
}

// accountID returns the ID under which the service keeps the account of a server.
func accountID(path, name string) (string, error) {
	m, err := loadServer(path, name)
	if err != nil {
		return "", err
	}
	srv := m.Servers[name]
	switch {
	case srv.Transport == "stdio":
		return "", fmt.Errorf("%s runs on this computer, so it has no account to sign in to", name)
	case srv.EffectiveAuthTier() == "vaulted_header":
		return "", fmt.Errorf("%s uses a stored key and no sign-in. Set the key with: mcpscope vault set-header %s <header> --value-stdin. Take it away with: mcpscope vault clear-headers %s", name, name, name)
	case !srv.UsesDaemonProxy():
		return "", fmt.Errorf("each agent connects to %s by itself. If it needs a sign-in, do that in the agent", name)
	}
	return srv.EffectiveBrokerID(name), nil
}

// login starts a sign-in. The service finishes it when the browser comes back to it.
func login(path, id string, noBrowser, asJSON bool) error {
	return callService(path, remoteTimeout, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		name := catalogName(m, id)
		res, err := bc.LoginServer(ctx, id, noBrowser)
		if err != nil {
			if reason := answered(err); reason != "" {
				return signInFailed(id, name, m.Servers[name].URL, reason, asJSON)
			}
			return tooSlow(bc, name, err) // the service asks the server where to sign in
		}
		if asJSON {
			return printJSON(res)
		}
		st, _ := stateOf(ctx, bc, id)
		idle := unused(name, "", st.ID != "" && !st.Enabled, isOn(m, name))
		if res["sign_in"] == "not_needed" {
			var refused *failure.RefusedCall
			raw, _ := json.Marshal(res["refused_call"])
			_ = json.Unmarshal(raw, &refused)
			say("%s\n", signInNotNeeded(name, "", refused, idle))
			return nil
		}
		if opened, _ := res["browser_opened"].(bool); !opened {
			say("Open this link to sign in to %s:\n%s\n", name, fmt.Sprint(res["auth_url"]))
			return nil
		}
		say("Finish the sign-in to %s in your browser. %s\n", name, cmp.Or(idle, "After that, every agent can use it."))
		return nil
	})
}

// signInNotNeeded is for somebody who wants to sign in at a server that offers no sign-in and works
// without one. where is empty, or " on <host>" for another computer. idle is from unused.
func signInNotNeeded(name, where string, refused *failure.RefusedCall, idle string) string {
	if refused == nil {
		return name + " needs no sign-in. " + cmp.Or(idle, "Agents"+where+" can use it already.")
	}
	words := failure.Server{Name: name}.Refused(*refused)
	words.Cause = name + " shows its tools to everybody, but it " + refused.String()
	words.Fix += where
	return words.String()
}

// signInFailed says in words why a sign-in could not start, and what helps. The JSON has the raw text.
func signInFailed(id, name, url, reason string, asJSON bool) error {
	words := failure.Server{Name: name, Address: failure.Address(url)}.Explain(reason)
	words.App = "" // who works in a terminal needs only the command
	err := errors.New(words.String())
	if asJSON {
		return errors.Join(printJSON(map[string]any{"server": id, "error": reason}), err)
	}
	return err
}

func logout(path, id string, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		before, err := stateOf(ctx, bc, id)
		if err != nil {
			return err
		}
		if err := bc.LogoutServer(ctx, id); err != nil { // it also ends a sign-in that waits for its person
			return err
		}
		none := before.AccountStatus == "none"
		if asJSON {
			return printJSON(map[string]any{"server": id, "logged_out": !none})
		}
		name := catalogName(m, id)
		if none {
			say("%s has no sign-in here.\n", name)
			return nil
		}
		words := "No agent can use it until you sign in again with: mcpscope login " + name
		switch st := answerOf(ctx, bc, id); {
		case st.AccountStatus == "none" && isOn(m, name):
			words = "It also works without a sign-in, so agents can still use it."
		case st.AccountStatus == "none":
			words = "It also works without a sign-in."
		case st.SignInUnknown && !st.Enabled:
			words = "It is still paused. After that it may also work without a sign-in, and MCPScope will ask it."
		case st.SignInUnknown:
			words = "It may also work without a sign-in, and MCPScope will ask it. To keep agents away from it: mcpscope pause " + name
		}
		say("Signed out of %s. %s\n", name, words)
		return nil
	})
}
