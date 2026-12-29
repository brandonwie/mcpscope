package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"strings"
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
	socket := fs.String("socket", "", "`file` of the control socket (default: run/mcpscope.sock in the state folder, or socket_path in the manifest if you changed it)")
	return func([]string) error {
		if err := checkOldHome(*path); err != nil {
			return err
		}
		d, err := daemon.New(daemon.Options{ManifestPath: *path, StateDir: *stateDir, ListenAddr: *listen, SocketPath: *socket})
		if err != nil {
			return err
		}
		if err := d.Start(); err != nil {
			return startError(*path, d.SocketPath(), err)
		}
		fmt.Fprintf(os.Stderr, "mcpscope service %s listens on %s and unix://%s (instance %s)\n",
			version.Version, d.ListenURL(), d.SocketPath(), d.InstanceID())

		stopped := make(chan os.Signal, 2)
		signal.Notify(stopped, syscall.SIGINT, syscall.SIGTERM)
		<-stopped
		signal.Stop(stopped) // a second Ctrl-C waits for nothing
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return d.Shutdown(ctx)
	}
}

// startError says who has the place of the service. The error itself names only an address. These words
// are also what "mcpscope status" shows then, because they are the last ones in the log.
func startError(path, socket string, err error) error {
	taken := errors.Is(err, syscall.EADDRINUSE)
	if long := manifest.CheckSocketPath(socket); long != nil && errors.Is(err, syscall.EINVAL) {
		return long
	}
	if !taken && !strings.Contains(err.Error(), "already listening") {
		return err
	}
	if _, noService := askService(path); noService == nil {
		return errors.New("the MCPScope service already runs. See it with: mcpscope service status")
	}
	if !taken {
		if installedHere() {
			return errors.New("the service does not answer. Restart it with: mcpscope service restart")
		}
		return errors.New(hungByHand)
	}
	address := "the address of the service"
	var at *net.OpError
	if errors.As(err, &at) && at.Addr != nil {
		address += ", " + at.Addr.String()
	}
	program := "another program"
	if name := whoListens(at); name != "" {
		program = name
	}
	return fmt.Errorf("%s has %s. Quit that program, or change base_url in %s", program, address, tilde(path))
}

// whoListens names the program that has an address, or returns "". Other users' programs have no name here.
func whoListens(at *net.OpError) string {
	if at == nil || at.Addr == nil {
		return ""
	}
	_, port, _ := net.SplitHostPort(at.Addr.String())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		out, _ := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-iTCP:"+port, "-sTCP:LISTEN", "-Fpc").Output()
		if found := regexp.MustCompile(`(?m)^p(\d+)\nc(.+)$`).FindSubmatch(out); found != nil {
			return fmt.Sprintf("%s (process %s)", found[2], found[1])
		}
		return ""
	}
	out, _ := exec.CommandContext(ctx, "ss", "-Hltnp", "sport = :"+port).Output()
	if found := regexp.MustCompile(`\(\("([^"]+)",pid=(\d+)`).FindSubmatch(out); found != nil {
		return fmt.Sprintf("%s (process %s)", found[1], found[2])
	}
	return ""
}

func setupStdioShim(fs *flag.FlagSet) action {
	var o stdioshim.Options
	global := fs.Bool("global", false, "start the command from the agent’s personal settings")
	fs.StringVar(&o.Repo, "repo", "", "`repo` that the agent works in, by name")
	fs.StringVar(&o.Server, "server", "", "`server` that the command starts")
	fs.StringVar(&o.ManifestPath, "manifest", manifest.DefaultManifestPath(), "manifest `file`")
	fs.StringVar(&o.StateDir, "state-dir", manifest.DefaultStateDir(), "state `folder`")
	fs.StringVar(&o.Socket, "socket", "", "`file` of the control socket")
	return func(args []string) error {
		if *global {
			if o.Repo != "" {
				return usagef("choose either --global or --repo")
			}
			o.Repo = manifest.GlobalScope
		}
		if o.Repo == "" || o.Server == "" {
			return usagef("stdio-shim needs --server and either --global or --repo")
		}
		o.Command = args
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer cancel()
		return stdioshim.Run(ctx, o, os.Stdin, os.Stdout)
	}
}
