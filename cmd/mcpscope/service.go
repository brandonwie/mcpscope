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
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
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

func launchctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", args[0], err, out)
	}
	return nil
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
	s := serviceStatus{Platform: runtime.GOOS, Label: serviceLabel, BinaryPath: binary, PlistPath: filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")}
	if runtime.GOOS == "darwin" {
		fi, e := os.Stat(s.PlistPath)
		s.Installed = e == nil && fi.Mode().IsRegular()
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

func cmdService(args []string) error {
	fs := flag.NewFlagSet("service", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, nil)); err != nil {
		return err
	}
	action := fs.Arg(0)
	if fs.NArg() != 1 || (action != "status" && action != "install" && action != "uninstall") {
		return errors.New("usage: mcpscope service <status|install|uninstall> [--json]")
	}
	s, err := getServiceStatus()
	if err != nil {
		return err
	}
	if action != "status" {
		if runtime.GOOS == "darwin" {
			if err = manageService(s, action == "install"); err != nil {
				return err
			}
			s, err = getServiceStatus()
			if err != nil {
				return err
			}
		} else if !*asJSON {
			return errors.New("LaunchAgents require macOS")
		}
	}
	if *asJSON {
		return printJSON(s)
	}
	fmt.Printf("%s (%s) installed=%t loaded=%t socket_alive=%t\n%s\n", s.Label, s.Platform, s.Installed, s.Loaded, s.SocketAlive, s.PlistPath)
	return nil
}
