package main

import (
	"context"
	"flag"
	"fmt"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

func noBrowserFlag(fs *flag.FlagSet) *bool {
	return fs.Bool("no-browser", false, "print the sign-in link instead of opening the browser")
}

func sshFlag(fs *flag.FlagSet) *string {
	return fs.String("ssh", "", "sign in the service on this SSH `host`, with the browser of this computer")
}

// login starts a sign-in. The service finishes it when the browser comes back to it.
func login(path, id, name string, noBrowser, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, _ *manifest.Manifest) error {
		res, err := bc.LoginServer(ctx, id, noBrowser)
		if err != nil {
			return err
		}
		if asJSON {
			return printJSON(res)
		}
		if opened, _ := res["browser_opened"].(bool); !opened {
			fmt.Printf("Open this link to sign in to %s:\n%v\n", name, res["auth_url"])
			return nil
		}
		fmt.Printf("Finish the sign-in to %s in your browser. After that, every agent can use it.\n", name)
		return nil
	})
}

func logout(path, id, name string, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, _ *manifest.Manifest) error {
		if err := bc.LogoutServer(ctx, id); err != nil {
			return err
		}
		if asJSON {
			return printJSON(map[string]any{"server": id, "logged_out": true})
		}
		fmt.Printf("Signed out of %s. No agent can use it until you sign in again with: mcpscope broker login %s\n", name, name)
		return nil
	})
}
