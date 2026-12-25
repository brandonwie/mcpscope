package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/status"
	"github.com/brandonwie/mcpscope/internal/term"
)

const serviceLabel = "dev.brandonwie.mcpscope.daemon"

// goos is the system of this computer, and canInstall reports whether launchd or systemd can run the
// service for this user. They are variables, because a test plays every kind of computer.
var (
	goos       = runtime.GOOS
	canInstall = func() bool { return status.CanInstallService(context.Background()) }
)

type serviceStatus struct {
	Platform       string `json:"platform"`
	Label          string `json:"label"`
	PlistPath      string `json:"plist_path"`
	BinaryPath     string `json:"binary_path"` // this command
	Installed      bool   `json:"installed"`
	Loaded         bool   `json:"loaded"`
	SocketAlive    bool   `json:"socket_alive"`
	ServiceBinary  string `json:"service_binary"`   // the program of the installed service, or empty
	RunsThisBinary bool   `json:"runs_this_binary"` // that program is this command
	CanInstall     bool   `json:"can_install"`      // `service install` works on this computer
	Reason         string `json:"reason,omitempty"` // why this command leaves the installed service alone

	installed serviceEntry // the service that Reason is about
}

// The values of Reason.
const (
	otherSetup       = "other_setup"       // the service works with other files
	temporaryProgram = "temporary_program" // the service is another program, and this one will be gone
)

// renderPlist returns the LaunchAgent. It keeps a PATH like renderUnit does.
// Every request of an agent goes through the service, and without Interactive macOS holds back its
// processor time and its disk.
func renderPlist(e serviceEntry, pathEnv string) []byte {
	escape := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	log := filepath.Join(manifest.LogsDir(e.stateDir), "daemon.log")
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
 <key>EnvironmentVariables</key><dict>
  <key>PATH</key><string>%s</string>
 </dict>
 <key>KeepAlive</key><true/>
 <key>RunAtLoad</key><true/>
 <key>ProcessType</key><string>Interactive</string>
 <key>StandardOutPath</key><string>%s</string>
 <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, serviceLabel, escape(e.program), escape(e.stateDir), escape(e.settings), escape(pathEnv), escape(log), escape(log)))
}

// renderUnit returns the systemd user unit. It keeps the installing shell's PATH,
// because systemd starts services with a short one that lacks npx and uvx.
func renderUnit(e serviceEntry, pathEnv string) []byte {
	percent := strings.NewReplacer("%", "%%").Replace
	quote := func(s string) string {
		return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "%", "%%").Replace(s) + "\""
	}
	arg := func(s string) string { return strings.ReplaceAll(quote(s), "$", "$$") }
	log := percent(filepath.Join(manifest.LogsDir(e.stateDir), "daemon.log"))
	return []byte(fmt.Sprintf(`[Unit]
Description=MCPScope service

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
`, arg(e.program), arg(e.stateDir), arg(e.settings), quote("PATH="+pathEnv), log, log))
}

// systemFolders are the whole PATH of a program that launchd starts, such as the app.
var systemFolders = []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}

// pathForService returns the PATH that finds npx and uvx, because the service starts the local
// servers with them. A terminal has it, and the app must ask the login shell.
func pathForService() string {
	path := os.Getenv("PATH")
	if slices.ContainsFunc(filepath.SplitList(path), func(dir string) bool { return !slices.Contains(systemFolders, dir) }) {
		return path
	}
	if long := loginShellPath(); long != "" {
		return long
	}
	return path
}

func loginShellPath() (path string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Many people set PATH in a file that only an interactive shell reads.
	cmd := exec.CommandContext(ctx, os.Getenv("SHELL"), "-ilc", "/usr/bin/env")
	cmd.WaitDelay = time.Second // something that the shell started can keep the output open
	out, _ := cmd.Output()      // an error in the startup files does not make the PATH wrong
	for _, line := range strings.Split(string(out), "\n") {
		if value, ok := strings.CutPrefix(line, "PATH="); ok {
			path = value
		}
	}
	return path
}

// The calls to the service manager are variables, because a test must never change the
// services of the computer it runs on.
var (
	launchctl = func(args ...string) error { return runTool(10*time.Second, nil, "/bin/launchctl", args...) }
	systemctl = func(args ...string) error {
		return runTool(20*time.Second, nil, "systemctl", append([]string{"--user"}, args...)...)
	}
)

// runTool runs a tool of the system. Without env the tool gets the variables of this command.
func runTool(limit time.Duration, env []string, tool string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", filepath.Base(tool), strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}

// servicePath returns the file that registers the background service: a
// LaunchAgent plist on macOS, a systemd user unit elsewhere.
func servicePath(home string) string {
	if config := os.Getenv("XDG_CONFIG_HOME"); config != "" && goos != "darwin" {
		return filepath.Join(config, "systemd", "user", serviceLabel+".service")
	}
	return usualServicePath(home)
}

func usualServicePath(home string) string {
	if goos == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")
	}
	return filepath.Join(home, ".config", "systemd", "user", serviceLabel+".service")
}

func manageSystemd(s serviceStatus, install bool) error {
	unit := filepath.Base(s.PlistPath)
	if !install && !s.Installed {
		return nil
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
	err := apply(renderUnit(ownEntry(s.BinaryPath), pathForService()), reload, enable, restart)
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
	s := serviceStatus{Platform: goos, Label: serviceLabel, BinaryPath: binary, PlistPath: servicePath(home), CanInstall: canInstall()}
	if entry, err := readEntry(s.PlistPath); err == nil {
		s.Installed, s.ServiceBinary, s.RunsThisBinary = true, entry.program, samePath(entry.program, binary)
	}
	if goos == "darwin" {
		s.Loaded = launchctl("print", serviceDomain()+"/"+serviceLabel) == nil
	} else {
		s.Loaded = s.Installed && systemctl("is-active", "--quiet", filepath.Base(s.PlistPath)) == nil
	}
	s.SocketAlive = serviceAnswers()
	s.Reason, s.installed = ownEntry(binary).keepAway(home)
	return s, nil
}

// keepAway returns why this command must not change the installed service, and what that service
// starts. A test did that once, and the real service was gone. The test had folders of its own, but
// there is only one installed service for each user, also with another HOME.
func (own serviceEntry) keepAway(home string) (reason string, installed serviceEntry) {
	for _, file := range []string{servicePath(home), usualServicePath(userHome())} {
		entry, err := readEntry(file)
		switch {
		case err != nil: // nothing is installed
		case !entry.sameSetup(own):
			return otherSetup, entry
		case temporary(own.program) && !samePath(entry.program, own.program):
			return temporaryProgram, entry
		}
	}
	return "", serviceEntry{}
}

// serviceAnswers reports whether a service listens on the control socket.
func serviceAnswers() bool {
	client, err := serviceClient(manifest.DefaultManifestPath())
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return client.Health(ctx) == nil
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
		if launchctl("print", domain+"/"+serviceLabel) != nil && !serviceAnswers() {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// startLimit is generous, because macOS checks a new program before its first start. It is a
// variable for the test.
var startLimit = 10 * time.Second

func waitServiceSocketAlive() {
	deadline := time.Now().Add(startLimit)
	for time.Now().Before(deadline) {
		if serviceAnswers() {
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
	data := renderPlist(ownEntry(s.BinaryPath), pathForService())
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

// installedHere reports whether this computer starts the service of these settings by itself.
func installedHere() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	entry, err := readEntry(servicePath(home))
	return err == nil && entry.sameSetup(ownEntry(""))
}

func setupService(fs *flag.FlagSet) action {
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		s, err := getServiceStatus()
		if err != nil {
			return err
		}
		var now *broker.DaemonInfo
		verb, wasInstalled := args[0], s.Installed
		if verb != "status" {
			s, now, err = changeService(s, verb)
		}
		if *asJSON { // a refusal has its reason in there
			return errors.Join(printJSON(s), err)
		}
		if err != nil {
			return err
		}
		p := term.New(os.Stdout)
		switch {
		case now != nil:
			p.Printf("%s the service. It runs version %s.\n", map[string]string{"install": "Installed", "restart": "Restarted"}[verb], build(now.Version, now.Commit))
		case verb == "uninstall" && wasInstalled:
			p.Printf("Removed the service.\n")
		}
		s.print(p)
		return nil
	}
}

// changeService installs, restarts or removes the service. After a start it also returns who answers.
func changeService(s serviceStatus, verb string) (serviceStatus, *broker.DaemonInfo, error) {
	if err := s.mayChange(verb); err != nil {
		return s, nil, err
	}
	manage := manageService
	if goos != "darwin" {
		manage = manageSystemd
	}
	before, _ := askService(manifest.DefaultManifestPath())
	err := manage(s, verb != "uninstall")
	if after, e := getServiceStatus(); e == nil {
		s = after
	}
	if err != nil || verb == "uninstall" {
		return s, nil, err
	}
	now, err := startedService(before)
	return s, now, err
}

// mayChange refuses what cannot work or would harm, while nothing is changed yet.
func (s serviceStatus) mayChange(verb string) error {
	if verb != "uninstall" {
		if err := checkOldHome(manifest.DefaultManifestPath()); err != nil {
			return err
		}
	}
	switch {
	case s.Reason != "":
		return s.keptAway(verb)
	case verb == "uninstall" && s.Installed && !s.CanInstall:
		return fmt.Errorf("this host has no systemd user services that could stop the service. If none runs, delete this file: %s", tilde(s.PlistPath))
	case verb == "uninstall":
		return nil
	case !s.CanInstall && s.SocketAlive && verb == "restart":
		return restartByHand()
	case !s.CanInstall:
		return errors.New("this host has no systemd user services, so start `mcpscope serve` from its own startup script")
	case !s.Installed && !s.Loaded && s.SocketAlive: // two services cannot have the same address
		which := "the one that runs now"
		if pid := servicePID(); pid != 0 {
			which += fmt.Sprintf(" (process %d)", pid)
		}
		return fmt.Errorf("the service is not installed: another program started %s. First %s, then run: mcpscope service install", which, howToStop())
	case !s.Installed && verb == "restart":
		return errors.New("the service is not installed. Install and start it with: mcpscope service install")
	}
	return nil
}

// keptAway says why the installed service stays as it is, and which command changes it.
func (s serviceStatus) keptAway(verb string) error {
	if s.Reason == otherSetup {
		advice := map[string]string{"install": "To replace it, first remove it", "restart": "Restart it", "uninstall": "Remove it"}[verb]
		own := "\nStart a service for the files of this command with: mcpscope serve"
		if s.SocketAlive || verb == "uninstall" { // it runs, or nobody asked for one
			own = ""
		}
		if verb == "install" {
			verb = "uninstall"
		}
		return fmt.Errorf("%s, so nothing was changed.\n%s with: MCPSCOPE_STATE_DIR=%s MCPSCOPE_MANIFEST=%s mcpscope service %s%s",
			s.difference(), advice, shellPath(s.installed.stateDir), shellPath(s.installed.settings), verb, own)
	}
	text := "this program is in a temporary folder, " + filepath.Dir(s.BinaryPath) + ", so it does not change the installed service. "
	if _, err := os.Stat(s.installed.program); err != nil {
		return errors.New(text + "Move it to a lasting one first, such as ~/.local/bin")
	}
	return errors.New(text + "Use the program of that service: " + shellPath(s.installed.program) + " service " + verb)
}

// difference says which files the installed service uses, and which ones this command.
func (s serviceStatus) difference() string {
	own := ownEntry(s.BinaryPath)
	if samePath(s.installed.stateDir, own.stateDir) {
		return fmt.Sprintf("the installed service uses the settings file %s, and this command uses %s", tilde(s.installed.settings), tilde(own.settings))
	}
	return fmt.Sprintf("the installed service uses the folder %s, and this command uses %s", tilde(s.installed.stateDir), tilde(own.stateDir))
}

// restartByHand says how to restart a service that MCPScope did not start. Without systemd, a script of
// the user usually starts it again by itself.
func restartByHand() error {
	if pid := servicePID(); pid != 0 {
		return fmt.Errorf("MCPScope did not start the service that runs now (process %d), so it cannot restart it. End it with: kill %d. Then start `mcpscope serve` as before, if your start-up script does not do that.", pid, pid)
	}
	return errors.New("MCPScope did not start the service that runs now, so it cannot restart it. End it, and then start `mcpscope serve` as before, if your start-up script does not do that.")
}

// servicePID returns the process number of the running service, or 0. A service before 0.4 does not tell it.
func servicePID() int {
	client, err := serviceClient(manifest.DefaultManifestPath())
	if err != nil {
		return 0
	}
	resp, err := client.HTTPClient.Get("http://localhost/healthz") // the client knows only the control socket
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var service struct{ PID int }
	_ = json.NewDecoder(resp.Body).Decode(&service)
	return service.PID
}

// howToStop says how to end a service that is not installed. Only a Mac has the app.
func howToStop() string {
	if goos == "darwin" {
		return "quit the MCPScope app or the terminal that runs it"
	}
	return "stop it in the terminal that runs it"
}

// startedService asks who answers after a start. The service manager also reports success for a
// service that ends at once. before is the one that answered before the start, or nil.
func startedService(before *broker.DaemonInfo) (*broker.DaemonInfo, error) {
	now, err := askService(manifest.DefaultManifestPath())
	switch {
	case err != nil:
		return nil, fmt.Errorf("the service is installed, but it does not answer. Its log says why: %s", tilde(serviceLog()))
	case before != nil && before.InstanceID != "" && before.InstanceID == now.InstanceID:
		return nil, fmt.Errorf("the service that runs now is not the installed one, so it did not restart. First %s, then try again", howToStop())
	}
	return now, nil
}

func serviceLog() string {
	return filepath.Join(manifest.LogsDir(manifest.DefaultStateDir()), "daemon.log")
}

func (s serviceStatus) print(p *term.Printer) {
	const byHand = "This computer has no systemd for your user, so your own start-up script must keep `mcpscope serve` running."
	here := s.Installed && s.Reason != otherSetup
	switch {
	case here && s.SocketAlive:
		p.Printf("The service is %s. It starts by itself when you log in.\n", p.Green("running"))
	case here && s.CanInstall:
		p.Printf("The service is installed, but it %s. Read %s, then run: mcpscope service restart\n", p.Red("does not answer"), tilde(serviceLog()))
	case s.Reason == otherSetup && s.SocketAlive:
		p.Printf("The service is %s. It stops with the program that started it.\n", p.Green("running"))
	case s.Reason == otherSetup:
		p.Printf("The service is %s. Start it with: mcpscope serve\n", p.Yellow("not running"))
	case s.SocketAlive && s.CanInstall:
		p.Printf("The service is %s, but it is not installed. It stops with the program that started it.\nTo keep it running, first %s, then run: mcpscope service install\n", p.Green("running"), howToStop())
	case s.SocketAlive:
		p.Printf("The service is %s. "+byHand+"\n", p.Green("running"))
	case s.CanInstall:
		p.Printf("The service is %s. Start it with: mcpscope service install\n", p.Yellow("not installed"))
	default:
		p.Printf("The service is %s. Start it with: mcpscope serve\n"+byHand+"\n", p.Yellow("not running"))
	}
	if s.Reason == otherSetup {
		p.Printf("%s.\n", sentence(s.difference()))
	}
	if s.Installed {
		p.Printf("  file: %s\n", tilde(s.PlistPath))
	}
	if s.ServiceBinary != "" && !s.RunsThisBinary {
		p.Printf("  program: %s (this command is another one)\n", tilde(s.ServiceBinary))
	}
}
