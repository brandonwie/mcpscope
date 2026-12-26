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
	"github.com/brandonwie/mcpscope/internal/oauth"
	"github.com/brandonwie/mcpscope/internal/renderer"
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
	Unresponsive   bool   `json:"unresponsive,omitempty"`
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
			return notStopped(err)
		}
		if err := os.Remove(s.PlistPath); err != nil {
			return err
		}
		return systemctl("daemon-reload")
	}
	if err := manifest.PrivateDir(manifest.LogsDir(manifest.DefaultStateDir())); err != nil {
		return err
	}
	var old []byte
	if s.Installed {
		var err error
		if old, err = os.ReadFile(s.PlistPath); err != nil {
			return err
		}
	}
	run := func(steps ...[]string) error {
		for _, step := range steps {
			if err := systemctl(step...); err != nil {
				return err
			}
		}
		return nil
	}
	if err := writePlist(s.PlistPath, renderUnit(ownEntry(s.BinaryPath), pathForService())); err != nil {
		return renderer.FileError(s.PlistPath, err) // nothing is changed yet
	}
	reload, enable, restart := []string{"daemon-reload"}, []string{"enable", unit}, []string{"restart", unit}
	err := run(reload, enable, restart)
	if err == nil {
		waitServiceSocketAlive()
		return nil
	}
	switch {
	case !s.Installed:
		err = alsoSay(err, run([]string{"disable", "--now", unit}), os.Remove(s.PlistPath), run(reload))
	case s.Loaded:
		again := errors.Join(writePlist(s.PlistPath, old), run(reload, restart))
		if again == nil {
			waitServiceSocketAlive()
		}
		err = alsoSay(err, again)
	default:
		err = alsoSay(err, writePlist(s.PlistPath, old), run(reload))
	}
	return notStarted(err)
}

// systemName is who starts and stops the service.
func systemName() string {
	if goos == "darwin" {
		return "macOS"
	}
	return "systemd"
}

// notStarted says first what runs now, after everything went back. The words of launchctl or systemctl come
// last, because they help few people.
func notStarted(cause error) error {
	if serviceAnswers() {
		return fmt.Errorf("%s could not start the new service, so the one from before runs again.\n%w", systemName(), cause)
	}
	return fmt.Errorf("%s could not start the service, and none runs now. Try again with: mcpscope service install\n%w", systemName(), cause)
}

func notStopped(cause error) error {
	return fmt.Errorf("%s could not stop the service, so nothing was changed.\n%w", systemName(), cause)
}

// alsoSay adds more errors to err. The second try to start a service often fails with the same words.
func alsoSay(err error, more ...error) error {
	for _, next := range more {
		if next != nil && !strings.Contains(err.Error(), next.Error()) {
			err = errors.Join(err, next)
		}
	}
	return err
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
	s.SocketAlive, s.Unresponsive = probeService()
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
	alive, _ := probeService()
	return alive
}

// A service that accepts a connection and never answers still owns its socket.
func probeService() (alive, unresponsive bool) {
	client, err := serviceClient(manifest.DefaultManifestPath())
	if err != nil {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = client.Health(ctx)
	return err == nil, errors.Is(err, context.DeadlineExceeded)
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

// stopLimit is a bit longer than the service gives its last requests. It is a variable for the test.
var stopLimit = 6 * time.Second

func waitServiceStopped(domain string) (stopped bool) {
	deadline := time.Now().Add(stopLimit)
	for time.Now().Before(deadline) {
		if launchctl("print", domain+"/"+serviceLabel) != nil && !serviceAnswers() {
			return true
		}
		time.Sleep(20 * time.Millisecond) // short, because no agent has its servers until the next start
	}
	return false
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
		if err := manifest.PrivateDir(manifest.LogsDir(manifest.DefaultStateDir())); err != nil {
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
	back := func() error {
		if s.Installed {
			return writePlist(s.PlistPath, old)
		}
		return os.Remove(s.PlistPath)
	}
	if install { // first, because this can fail, and then the service that runs must not be stopped
		if err := writePlist(s.PlistPath, renderPlist(ownEntry(s.BinaryPath), pathForService())); err != nil {
			return renderer.FileError(s.PlistPath, err)
		}
	}
	stopped := true
	if s.Loaded {
		// An error alone says little: launchctl also gives one for a service that needs a while to end, or that is
		// gone already.
		err := launchctl("bootout", domain+"/"+serviceLabel)
		if stopped = waitServiceStopped(domain); err != nil && !stopped {
			if install {
				err = alsoSay(err, back())
			}
			return notStopped(err)
		}
	}
	if !install {
		if s.Installed {
			return os.Remove(s.PlistPath)
		}
		return nil
	}
	start := func() error { return launchctl("bootstrap", domain, s.PlistPath) }
	err = start()
	if err == nil || stopped && launchctl("print", domain+"/"+serviceLabel) == nil { // another program was faster, so the file is its own
		waitServiceSocketAlive()
		return nil
	}
	err = alsoSay(err, back())
	if s.Loaded && s.Installed {
		waitServiceStopped(domain)
		again := start()
		if again == nil {
			waitServiceSocketAlive()
		}
		err = alsoSay(err, again)
	}
	return notStarted(err)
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

// changeService installs, restarts or removes the service. After a start it also returns who answers. One
// command at a time does that: of two at once, the slower one would take back what the other one did.
func changeService(s serviceStatus, verb string) (after serviceStatus, now *broker.DaemonInfo, err error) {
	after = s
	if err := s.mayChange(verb); err != nil {
		return after, nil, err
	}
	err = manifest.WithLock(filepath.Join(manifest.DefaultStateDir(), "service"), func() (err error) {
		if s, err = getServiceStatus(); err != nil { // the one before can have changed it
			return err
		}
		after = s
		if err := s.mayChange(verb); err != nil {
			return err
		}
		manage := manageService
		if goos != "darwin" {
			manage = manageSystemd
		}
		before, _ := askService(manifest.DefaultManifestPath())
		err = manage(s, verb != "uninstall")
		if fresh, e := getServiceStatus(); e == nil {
			after = fresh
		}
		if err != nil || verb == "uninstall" {
			return err
		}
		now, err = startedService(before)
		return err
	})
	return after, now, err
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
	case s.translocated() && verb != "uninstall":
		return errors.New("macOS runs this program from a temporary place, and a service would lose it there. " + s.lastingPlace())
	case verb == "uninstall" && s.Installed && !s.CanInstall:
		return fmt.Errorf("this host has no systemd user services that could stop the service. If none runs, delete this file: %s", tilde(s.PlistPath))
	case verb == "uninstall":
		return nil
	}
	if err := s.canStart(); err != nil { // before any advice to end the one that runs
		return err
	}
	switch {
	case s.Unresponsive && (!s.CanInstall || !s.Installed && !s.Loaded):
		return errors.New(hungByHand)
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

// canStart refuses to start a service that would end at once, or that would miss something. One that runs has read its
// settings and its key store before, so it still works, and what it cannot save is only in its memory.
func (s serviceStatus) canStart() error {
	if bc, err := serviceClient(manifest.DefaultManifestPath()); err == nil {
		if err := manifest.CheckSocketPath(bc.SocketPath); err != nil {
			return err
		}
	}
	misses, has, fix := "read its settings", "the settings from before", "Find out more with: mcpscope doctor"
	if _, err := manifest.Load(manifest.DefaultManifestPath()); err == nil || errors.Is(err, os.ErrNotExist) {
		keys := oauth.FindDamage("")
		if keys.Hidden {
			return fmt.Errorf("MCPScope cannot tell whether a new service could start, so nothing was changed. %w", keys)
		}
		if keys.Err == nil {
			if keys = oauth.CannotSave(""); keys.Err == nil || !s.SocketAlive {
				return nil
			}
			return fmt.Errorf("the service that runs now can have sign-ins that a new one would miss, so it stays. %w", keys)
		}
		misses, has, fix = "open its key store", "the sign-ins and keys in its memory", keys.Error()
	}
	text := "MCPScope cannot " + misses + ", so a new service could not start"
	if s.SocketAlive {
		text += ". The one that runs now still works with " + has + ", so it stays"
	}
	return errors.New(text + ". " + fix)
}

// translocated reports that macOS runs a downloaded app from a place that only this start has. That ends when
// a person moves the app.
func (s serviceStatus) translocated() bool {
	return strings.Contains(s.BinaryPath, "/AppTranslocation/")
}

func (s serviceStatus) lastingPlace() string {
	if s.translocated() {
		return "Move MCPScope to Applications first."
	}
	return "Move it to a lasting one first, such as ~/.local/bin"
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
		return errors.New(text + s.lastingPlace())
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

const hungByHand = "the service does not answer. Press Ctrl-C in the terminal running mcpscope serve or stop its start-up script. Then run mcpscope serve again."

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
		return nil, fmt.Errorf("the service is installed, but it does not answer. %s", whyNoAnswer())
	case before != nil && before.InstanceID != "" && before.InstanceID == now.InstanceID:
		return nil, fmt.Errorf("the service that runs now is not the installed one, so it did not restart. First %s, then try again", howToStop())
	}
	return now, nil
}

// whyNoAnswer names the error with which an installed service ended, or the file where it is.
func whyNoAnswer() string {
	if last := status.LastWords(); last != "" {
		return "It ended with this error: " + last
	}
	return "Its log says why: " + tilde(status.ServiceLog())
}

// lostProgram reports that the installed service starts a program that is not there any more.
func (s serviceStatus) lostProgram() bool {
	_, err := os.Stat(s.ServiceBinary)
	return s.Installed && s.Reason != otherSetup && s.CanInstall && s.ServiceBinary != "" && errors.Is(err, os.ErrNotExist)
}

func (s serviceStatus) print(p *term.Printer) {
	const byHand = "This computer has no systemd for your user, so your own start-up script must keep `mcpscope serve` running."
	here := s.Installed && s.Reason != otherSetup
	gone, obstacle := s.lostProgram(), s.canStart()
	if keys := (oauth.Damage{}); errors.As(obstacle, &keys) && keys.Hidden { // from this program, and not from the service
		obstacle = nil
	}
	switch {
	case s.Unresponsive && obstacle == nil && (s.Reason == otherSetup || !s.CanInstall || !here && !s.Loaded):
		p.Printf("%s\n", sentence(hungByHand))
	case obstacle != nil && !s.SocketAlive:
		p.Printf("The service is %s. %s\n", p.Red("not running"), sentence(obstacle.Error()))
	case gone && s.SocketAlive:
		p.Printf("The service is %s. It does not start again after a restart of this computer, because its program is %s: %s\nRepair it with: mcpscope service install\n",
			p.Green("running"), p.Red("gone"), tilde(s.ServiceBinary))
	case gone:
		p.Printf("The service is installed, but it %s, because its program is gone: %s\nRepair it with: mcpscope service install\n", p.Red("does not answer"), tilde(s.ServiceBinary))
	case here && s.CanInstall && s.SocketAlive:
		p.Printf("The service is %s. It starts by itself when you log in.\n", p.Green("running"))
	case here && s.CanInstall:
		p.Printf("The service is installed, but it %s. %s.\nThen run: mcpscope service restart\n", p.Red("does not answer"), whyNoAnswer())
	case s.Reason == otherSetup && s.SocketAlive:
		p.Printf("The service is %s. It stops with the program that started it.\n", p.Green("running"))
	case s.Reason == otherSetup:
		p.Printf("The service is %s. Start it with: mcpscope serve\n", p.Yellow("not running"))
	case s.SocketAlive && s.Loaded && !s.Installed: // macOS keeps a service without its file until the next login
		p.Printf("The service is %s. It does not start again after a restart of this computer, because its file is %s: %s\nRepair it with: mcpscope service install\n",
			p.Green("running"), p.Red("gone"), tilde(s.PlistPath))
	case s.SocketAlive && s.CanInstall:
		p.Printf("The service is %s, but it is not installed. It stops with the program that started it.\nTo keep it running, first %s, then run: mcpscope service install\n", p.Green("running"), howToStop())
	case s.SocketAlive:
		p.Printf("The service is %s. "+byHand+"\n", p.Green("running"))
	case s.CanInstall:
		p.Printf("The service is %s. Start it with: mcpscope service install\n", p.Yellow("not installed"))
	default:
		p.Printf("The service is %s. Start it with: mcpscope serve\n"+byHand+"\n", p.Yellow("not running"))
	}
	if obstacle != nil && s.SocketAlive {
		p.Printf("%s\n", sentence(obstacle.Error()))
	}
	if s.Reason == otherSetup {
		p.Printf("%s.\n", sentence(s.difference()))
	}
	if s.Installed {
		p.Printf("  file: %s\n", tilde(s.PlistPath))
	}
	if s.ServiceBinary != "" && !s.RunsThisBinary && !gone {
		p.Printf("  program: %s (this command is another one)\n", tilde(s.ServiceBinary))
	}
}
