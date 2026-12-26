package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

func loadManifest(path string) (*manifest.Manifest, error) {
	m, err := manifest.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, noManifest(path)
	}
	return m, err
}

// loadOrNew is for the commands that also work before there is a manifest.
func loadOrNew(path string) (*manifest.Manifest, error) {
	m, err := manifest.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return newManifest(), nil
	}
	return m, err
}

// noManifest says what to do about settings that are not there.
func noManifest(path string) error {
	if err := checkOldHome(path); err != nil {
		return err
	}
	text := "there is no manifest at " + tilde(path)
	if path == manifest.DefaultManifestPath() { // init would not create any other one
		text += ". Create one with: mcpscope init"
	}
	return errors.New(text)
}

// checkOldHome stops a command that would start new settings while those of version 0.2 wait for
// their move. After that the move would find new settings and leave the old ones out.
func checkOldHome(path string) error {
	if !manifest.LegacyHomePending(path) {
		return nil
	}
	return errors.New("your settings are still in the folders of MCPScope 0.2. Move them first with: mcpscope migrate-home")
}

// loadServer also checks that MCPScope has the server that a person named.
func loadServer(path, name string) (*manifest.Manifest, error) {
	m, err := loadManifest(path)
	if err != nil {
		return nil, err
	}
	if _, ok := m.Servers[name]; !ok {
		return nil, unknownServer(m, name)
	}
	return m, nil
}

// serviceID turns the name of a server into its ID in the service. The ID itself works too: the
// app and the scripts for version 0.3 pass it.
func serviceID(m *manifest.Manifest, ref string) (string, error) {
	if srv, named := m.Servers[ref]; named {
		return srv.EffectiveBrokerID(ref), nil
	}
	if catalogName(m, ref) != ref {
		return ref, nil
	}
	return "", unknownServer(m, ref)
}

// catalogName returns the name that people see for an ID of the service.
func catalogName(m *manifest.Manifest, id string) string {
	for _, name := range slices.Sorted(maps.Keys(m.Servers)) {
		if m.Servers[name].EffectiveBrokerID(name) == id {
			return name
		}
	}
	return id
}

// updateManifest runs one read-modify-write under the manifest lock, so that two writers
// never lose each other's change, and then lets a running service know.
func updateManifest(path string, update func(m *manifest.Manifest) error) error {
	err := manifest.WithLock(path, func() error {
		m, err := loadManifest(path)
		if err != nil {
			return err
		}
		return update(m)
	})
	if err == nil {
		tellService(path, manifest.DefaultStateDir())
	}
	return err
}

// tellService asks a running service to read the manifest again now. It is best effort: without a service there is
// nobody to tell, and a slow one notices the change by itself. Only one that refuses the settings never does.
func tellService(path, stateDir string) {
	tellServiceAfter(path, stateDir, "")
}

// A connection can make a backup without changing any settings. Tell the service once in either case.
func tellServiceAfter(path, stateDir, backupID string) {
	client, err := serviceOf(path, stateDir)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if backupID == "" {
		err = client.Reload(ctx)
	} else {
		err = client.ReloadAfterBackup(ctx)
	}
	if err := refusal(err); err != nil {
		warn("For now, agents get the same as before, because %s\n", err)
	}
}

// refusal says why a running service does not take the settings over, or nothing. An older version can know less than
// this program saves, and then it goes on with what it had.
func refusal(err error) error {
	if err == nil || answered(err) == "" {
		return nil
	}
	return fmt.Errorf("the MCPScope service does not accept the new settings: %s%s", strings.TrimRight(answered(err), "."), restartHint())
}

// serviceClient also works without a manifest, because the control socket has a usual place.
func serviceClient(path string) (*broker.Client, error) {
	return serviceOf(path, manifest.DefaultStateDir())
}

// serviceOf is serviceClient for another state folder. The service there can use other settings than these.
func serviceOf(path, stateDir string) (*broker.Client, error) {
	cfg := manifest.DefaultBroker()
	if m, err := manifest.Load(path); err == nil {
		cfg = m.Broker
	}
	return clientOf(cfg, stateDir)
}

// clientOf reaches the service of a state folder, unless the settings name a socket of their own.
func clientOf(cfg manifest.BrokerConfig, stateDir string) (*broker.Client, error) {
	if cfg.SocketPath == "" || cfg.SocketPath == manifest.DefaultBroker().SocketPath {
		cfg.SocketPath = manifest.SocketPath(stateDir)
	}
	return broker.NewClient(cfg)
}

// remoteTimeout is the limit for a request that the service passes on to a remote server. It is a
// variable for the test.
var remoteTimeout = time.Minute

// callService runs call against the running service. The limit is for all that call does.
func callService(manifestPath string, limit time.Duration, call func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error) error {
	m, err := loadManifest(manifestPath)
	if err != nil {
		return err
	}
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		return err
	}
	bc.HTTPClient.Timeout = 0   // the limit counts, which can be longer
	if limit > serviceTimeout { // nobody should wait that long to hear that the service hangs
		if reason, fix := outage(signOfLife(bc)); reason != "" {
			return errors.New(reason + fix)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return serviceError(tooSlow(bc, "the MCPScope service", call(ctx, bc, m)))
}

// stateOf returns what the service says about server id, or nothing when it does not know that server.
func stateOf(ctx context.Context, bc *broker.Client, id string) (broker.ServerStatus, error) {
	list, err := bc.ListServers(ctx)
	for _, st := range list {
		if st.ID == id {
			return st, nil
		}
	}
	return broker.ServerStatus{}, err
}

// answerPatience is how long a command waits for the answer of a new server. It is a variable for the
// tests.
var answerPatience = 3 * time.Second

// answerOf is stateOf for a server that can be new. The service asks such a server first whether it
// needs a sign-in, and this waits a moment for the answer.
func answerOf(ctx context.Context, bc *broker.Client, id string) broker.ServerStatus {
	ctx, cancel := context.WithTimeout(ctx, answerPatience)
	defer cancel()
	for {
		st, _ := stateOf(ctx, bc, id)
		if !st.Connecting || st.OAuthStatus != "sign_in_required" {
			return st
		}
		select {
		case <-ctx.Done():
			return st
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// signOfLife asks the service for the one answer that it always has at once.
func signOfLife(bc *broker.Client) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return bc.Health(ctx)
}

// tooSlow tells a slow answer of who from a service that hangs. The advice to restart the service
// does not help a person whose remote server is slow.
func tooSlow(bc *broker.Client, who string, err error) error {
	if !errors.Is(err, context.DeadlineExceeded) || signOfLife(bc) != nil {
		return err
	}
	return fmt.Errorf("%s did not answer in time. Try again in a moment", who)
}

// serviceError says in plain words that the service is not there, or what it answered.
func serviceError(err error) error {
	if err == nil {
		return nil
	}
	if reason, fix := outage(err); reason != "" {
		return errors.New(reason + fix)
	}
	if reason := answered(err); reason != "" {
		return errors.New(reason)
	}
	return err
}

// The client ends the error of a refused request with the JSON body of the reply. It cuts a long body,
// so this also finds a text without its end.
var replyError = regexp.MustCompile(`daemon \S+ \S+ returned HTTP \d+: \{.*?"error":("(?:[^"\\]|\\[^u]|\\u[0-9a-fA-F]{4})*)("?)`)

// answered returns the reason that the service gave for a refused request, or nothing.
func answered(err error) (reason string) {
	m := replyError.FindStringSubmatch(err.Error())
	if m == nil || json.Unmarshal([]byte(m[1]+`"`), &reason) != nil {
		return ""
	}
	if reason = failure.Clean(reason); m[2] == "" {
		reason += "..."
	}
	return reason
}

// restartHint says how to start the service again. A command does it only for an installed one: every
// other service belongs to the program that started it. Where none can be installed, the command says
// how to do it by hand.
func restartHint() string {
	if installedHere() || !canInstall() {
		return ". Restart it with: mcpscope service restart"
	}
	return ". " + sentence(howToStop()) + ", then start it again"
}

// outage says why the service cannot be reached, and how to change that. It returns nothing
// for an error that means something else.
func outage(err error) (reason, fix string) {
	var long *manifest.LongSocketError
	switch {
	case errors.As(err, &long):
		return long.Reason, ". " + long.Fix
	case notRunning(err):
		fix = ". Start it with: " + startCommand()
		if keys := oauth.FindDamage(""); keys.Err != nil && !keys.Hidden {
			fix = ". It cannot start now. " + keys.Error()
		}
		return "the MCPScope service is not running", fix
	case errors.Is(err, context.DeadlineExceeded):
		return "the MCPScope service does not answer", restartHint()
	case cutOff(err):
		return "the MCPScope service stopped before it answered", ". Run the command again"
	}
	return "", ""
}

// cutOff reports that the service closed a connection in the middle, such as at a restart.
func cutOff(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET)
}

// notRunning reports that nothing listens on the socket.
func notRunning(err error) bool {
	var long *manifest.LongSocketError
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) || errors.As(err, &long)
}

// startCommand names what starts the service on this computer.
func startCommand() string {
	switch {
	case !canInstall():
		return "mcpscope serve"
	case installedHere():
		return "mcpscope service restart" // it also starts one
	}
	return "mcpscope service install"
}
