package main

import (
	"context"
	"flag"
	"fmt"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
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
			return loginOverSSH(*sshHost, args[0], 3*time.Second)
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
		return "", fmt.Errorf("%s uses a stored key and no sign-in. Set the key with: mcpscope vault set-header %s <header> --value-stdin", name, name)
	case !srv.UsesDaemonProxy():
		return "", fmt.Errorf("each agent connects to %s by itself. If it needs a sign-in, do that in the agent", name)
	}
	return srv.EffectiveBrokerID(name), nil
}

// login starts a sign-in. The service finishes it when the browser comes back to it.
func login(path, id string, noBrowser, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		res, err := bc.LoginServer(ctx, id, noBrowser)
		if err != nil {
			return err
		}
		if asJSON {
			return printJSON(res)
		}
		name := catalogName(m, id)
		if opened, _ := res["browser_opened"].(bool); !opened {
			fmt.Printf("Open this link to sign in to %s:\n%v\n", name, res["auth_url"])
			return nil
		}
		fmt.Printf("Finish the sign-in to %s in your browser. After that, every agent can use it.\n", name)
		return nil
	})
}

func logout(path, id string, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		if err := bc.LogoutServer(ctx, id); err != nil {
			return err
		}
		if asJSON {
			return printJSON(map[string]any{"server": id, "logged_out": true})
		}
		name := catalogName(m, id)
		fmt.Printf("Signed out of %s. No agent can use it until you sign in again with: mcpscope login %s\n", name, name)
		return nil
	})
}
