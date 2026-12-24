package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/term"
	"github.com/brandonwie/mcpscope/internal/version"
)

const serviceLabel = "dev.brandonwie.mcpscope.daemon"

type serviceStatus struct {
	Platform    string `json:"platform"`
	Label       string `json:"label"`
	PlistPath   string `json:"plist_path"`
	BinaryPath  string `json:"binary_path"`
	Installed   bool   `json:"installed"`
	Loaded      bool   `json:"loaded"`
	SocketAlive bool   `json:"socket_alive"`
}

func renderPlist(binary, stateDir, manifestPath string) []byte {
	escape := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	log := filepath.Join(manifest.LogsDir(stateDir), "daemon.log")
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
 <key>Label</key><string>%s</string>
 <key>ProgramArguments</key><array>
  <string>%s</string><string>serve</string>
  <string>--state-dir</string><string>%s</string>
  <string>--manifest</string><string>%s</string>
 </array>
 <key>KeepAlive</key><true/>
 <key>RunAtLoad</key><true/>
 <key>StandardOutPath</key><string>%s</string>
 <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, serviceLabel, escape(binary), escape(stateDir), escape(manifestPath), escape(log), escape(log)))
}

// renderUnit returns the systemd user unit. It keeps the installing shell's PATH,
// because systemd starts services with a short one that lacks npx and uvx.
func renderUnit(binary, stateDir, manifestPath, pathEnv string) []byte {
	percent := strings.NewReplacer("%", "%%").Replace
	quote := func(s string) string {
		return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "%", "%%").Replace(s) + "\""
	}
	arg := func(s string) string { return strings.ReplaceAll(quote(s), "$", "$$") }
	log := percent(filepath.Join(manifest.LogsDir(stateDir), "daemon.log"))
	return []byte(fmt.Sprintf(`[Unit]
Description=MCPScope daemon

[Service]
Type=exec
ExecStart=%s serve --state-dir %s --manifest %s
Environment=%s
Restart=always
RestartSec=2
StandardOutput=append:%s
StandardError=append:%s

[Install]
WantedBy=default.target
`, arg(binary), arg(stateDir), arg(manifestPath), quote("PATH="+pathEnv), log, log))
}

// The calls to the service manager are variables, because a test must never change the
// services of the computer it runs on.
var (
	launchctl = func(args ...string) error { return runTool(10*time.Second, "/bin/launchctl", args...) }
	systemctl = func(args ...string) error {
		return runTool(20*time.Second, "systemctl", append([]string{"--user"}, args...)...)
	}
)

func runTool(limit time.Duration, tool string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	out, err := exec.CommandContext(ctx, tool, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", filepath.Base(tool), strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}

// servicePath returns the file that registers the background service: a
// LaunchAgent plist on macOS, a systemd user unit elsewhere.
func servicePath(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "systemd", "user", serviceLabel+".service")
}

func manageSystemd(s serviceStatus, install bool) error {
	unit := filepath.Base(s.PlistPath)
	if !install && !s.Installed {
		return nil
	}
	if err := systemctl("show-environment"); err != nil {
		return fmt.Errorf("this host has no systemd user services, so start `mcpscope serve` from its own startup script: %w", err)
	}
	if !install {
		if err := systemctl("disable", "--now", unit); err != nil {
			return err
		}
		if err := os.Remove(s.PlistPath); err != nil {
			return err
		}
		return systemctl("daemon-reload")
	}
	if err := os.MkdirAll(manifest.LogsDir(manifest.DefaultStateDir()), 0700); err != nil {
		return err
	}
	var old []byte
	if s.Installed {
		var err error
		if old, err = os.ReadFile(s.PlistPath); err != nil {
			return err
		}
	}
	apply := func(data []byte, steps ...[]string) error {
		if err := writePlist(s.PlistPath, data); err != nil {
			return err
		}
		for _, step := range steps {
			if err := systemctl(step...); err != nil {
				return err
			}
		}
		return nil
	}
	reload, enable, restart := []string{"daemon-reload"}, []string{"enable", unit}, []string{"restart", unit}
	err := apply(renderUnit(s.BinaryPath, manifest.DefaultStateDir(), manifest.DefaultManifestPath(), os.Getenv("PATH")), reload, enable, restart)
	if err == nil {
		waitServiceSocketAlive()
		return nil
	}
	if !s.Installed {
		return errors.Join(err, systemctl("disable", "--now", unit), os.Remove(s.PlistPath), systemctl("daemon-reload"))
	}
	if s.Loaded {
		return errors.Join(err, apply(old, reload, restart))
	}
	return errors.Join(err, apply(old, reload))
}

func serviceDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

func getServiceStatus() (serviceStatus, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return serviceStatus{}, err
	}
	binary, err := os.Executable()
	if err != nil {
		return serviceStatus{}, err
	}
	if real, e := filepath.EvalSymlinks(binary); e == nil {
		binary = real
	}
	s := serviceStatus{Platform: runtime.GOOS, Label: serviceLabel, BinaryPath: binary, PlistPath: servicePath(home)}
	fi, e := os.Stat(s.PlistPath)
	s.Installed = e == nil && fi.Mode().IsRegular()
	switch {
	case runtime.GOOS == "linux":
		s.Loaded = s.Installed && systemctl("is-active", "--quiet", filepath.Base(s.PlistPath)) == nil
	case runtime.GOOS == "darwin":
		s.Loaded = launchctl("print", serviceDomain()+"/"+serviceLabel) == nil
	}
	cfg := manifest.DefaultBroker()
	if m, e := manifest.Load(manifest.DefaultManifestPath()); e == nil {
		cfg = m.Broker
	}
	if client, e := broker.NewClient(cfg); e == nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		s.SocketAlive = client.Health(ctx) == nil
	}
	return s, nil
}

func writePlist(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mcpscope-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func waitServiceStopped(domain string) {
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		loaded := launchctl("print", domain+"/"+serviceLabel) == nil
		sockAlive := false
		if st, err := getServiceStatus(); err == nil {
			sockAlive = st.SocketAlive
		}
		if !loaded && !sockAlive {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func waitServiceSocketAlive() {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := getServiceStatus(); err == nil && st.SocketAlive {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
}

func manageService(s serviceStatus, install bool) error {
	domain := serviceDomain()
	if install {
		if err := os.MkdirAll(manifest.LogsDir(manifest.DefaultStateDir()), 0700); err != nil {
			return err
		}
	}
	var old []byte
	var err error
	if s.Installed {
		old, err = os.ReadFile(s.PlistPath)
		if err != nil {
			return err
		}
	}
	if s.Loaded {
		if err := launchctl("bootout", domain+"/"+serviceLabel); err != nil {
			return err
		}
		waitServiceStopped(domain)
	}
	if !install {
		if s.Installed {
			return os.Remove(s.PlistPath)
		}
		return nil
	}
	data := renderPlist(s.BinaryPath, manifest.DefaultStateDir(), manifest.DefaultManifestPath())
	err = writePlist(s.PlistPath, data)
	if err == nil {
		err = launchctl("bootstrap", domain, s.PlistPath)
		if err == nil {
			waitServiceSocketAlive()
			return nil
		}
		if s.Installed {
			err = errors.Join(err, writePlist(s.PlistPath, old))
		} else {
			err = errors.Join(err, os.Remove(s.PlistPath))
		}
	}
	if s.Loaded && s.Installed {
		waitServiceStopped(domain)
		err = errors.Join(err, launchctl("bootstrap", domain, s.PlistPath))
	}
	return err
}

// serviceInstalled reports if this computer starts the service by itself.
func serviceInstalled() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	fi, err := os.Stat(servicePath(home))
	return err == nil && fi.Mode().IsRegular()
}

func setupService(fs *flag.FlagSet) action {
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		verb := args[0]
		s, err := getServiceStatus()
		if err != nil {
			return err
		}
		if verb == "restart" && !s.Installed {
			if s.SocketAlive {
				return errors.New("the service is not installed: the app or a terminal started the one that runs now. Stop it there, then install it with: mcpscope service install")
			}
			return errors.New("the service is not installed. Install and start it with: mcpscope service install")
		}
		if verb != "status" {
			before := runningInstance()
			if s, err = changeService(s, verb != "uninstall"); err != nil {
				return err
			}
			if verb == "restart" && before != "" && runningInstance() == before {
				return errors.New("the service that runs now is not the installed one, so it did not restart. Stop it in the app or in the terminal that started it, then try again")
			}
		}
		if *asJSON {
			return printJSON(s)
		}
		p := term.New(os.Stdout)
		if verb == "restart" && s.SocketAlive {
			p.Printf("Restarted the service with version %s.\n", version.Version)
		}
		s.print(p)
		return nil
	}
}

// runningInstance identifies the service that answers now, or returns "".
func runningInstance() string {
	info, err := askService(manifest.DefaultManifestPath())
	if err != nil {
		return ""
	}
	return info.InstanceID
}

func changeService(s serviceStatus, install bool) (serviceStatus, error) {
	manage := manageService
	switch runtime.GOOS {
	case "darwin":
	case "linux":
		manage = manageSystemd
	default:
		return s, fmt.Errorf("MCPScope cannot install a background service on %s. Run `mcpscope serve` instead", runtime.GOOS)
	}
	if err := manage(s, install); err != nil {
		return s, err
	}
	return getServiceStatus()
}

func (s serviceStatus) print(p *term.Printer) {
	log := tilde(filepath.Join(manifest.LogsDir(manifest.DefaultStateDir()), "daemon.log"))
	switch {
	case s.Installed && s.SocketAlive:
		p.Printf("The service is %s. It starts by itself when you log in.\n", p.Green("running"))
	case s.Installed:
		p.Printf("The service is installed, but it %s. Read %s, then run: mcpscope service restart\n", p.Red("does not answer"), log)
	case s.SocketAlive:
		p.Printf("The service is %s, but it is not installed. It stops with the app or the terminal that started it.\nTo keep it running: mcpscope service install\n", p.Green("running"))
	default:
		p.Printf("The service is %s. Start it with: mcpscope service install\n", p.Yellow("not installed"))
	}
	if s.Installed {
		p.Printf("  file: %s\n", tilde(s.PlistPath))
	}
}
