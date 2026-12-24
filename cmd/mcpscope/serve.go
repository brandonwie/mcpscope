package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/daemon"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/stdioshim"
	"github.com/brandonwie/mcpscope/internal/version"
)

func setupServe(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	stateDir := fs.String("state-dir", manifest.DefaultStateDir(), "`folder` for the socket, the encrypted vault and the backups")
	listen := fs.String("listen", "", "`address` for the agents, on this computer only (default: base_url in the manifest)")
	socket := fs.String("socket", "", "`file` of the control socket (default: socket_path in the manifest)")
	return func([]string) error {
		d, err := daemon.New(daemon.Options{ManifestPath: *path, StateDir: *stateDir, ListenAddr: *listen, SocketPath: *socket})
		if err != nil {
			return err
		}
		if err := d.Start(); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "mcpscope daemon %s listening on %s and unix://%s (instance=%s)\n",
			version.Version, d.ListenURL(), d.SocketPath(), d.InstanceID())

		stopped := make(chan os.Signal, 2)
		signal.Notify(stopped, syscall.SIGINT, syscall.SIGTERM)
		<-stopped
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return d.Shutdown(ctx)
	}
}

func setupStdioShim(fs *flag.FlagSet) action {
	o := stdioshim.Options{Version: version.Version}
	fs.StringVar(&o.Repo, "repo", "", "`repo` that the agent works in, by name")
	fs.StringVar(&o.Server, "server", "", "`server` that the command starts")
	fs.StringVar(&o.ManifestPath, "manifest", manifest.DefaultManifestPath(), "manifest `file`")
	fs.StringVar(&o.StateDir, "state-dir", manifest.DefaultStateDir(), "state `folder`")
	fs.StringVar(&o.Socket, "socket", "", "`file` of the control socket")
	return func(args []string) error {
		o.Command = args
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer cancel()
		return stdioshim.Run(ctx, o, os.Stdin, os.Stdout)
	}
}
