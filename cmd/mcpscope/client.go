package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/onboard"
)

func loadManifest(path string) (*manifest.Manifest, error) {
	m, err := manifest.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("there is no manifest at %s. Create one with: mcpscope init", tilde(path))
	}
	return m, err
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

// tellService asks a running service to read the manifest again now. It is best effort:
// without a service there is nobody to tell.
func tellService(path, stateDir string) {
	cfg := manifest.DefaultBroker()
	if m, err := manifest.Load(path); err == nil {
		cfg = m.Broker
	}
	onboard.Reload(cfg, stateDir)
}

// serviceClient also works without a manifest, because the control socket has a usual place.
func serviceClient(path string) (*broker.Client, error) {
	cfg := manifest.DefaultBroker()
	if m, err := manifest.Load(path); err == nil {
		cfg = m.Broker
	}
	return broker.NewClient(cfg)
}

// callService runs call against the running service.
func callService(manifestPath string, timeout time.Duration, call func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error) error {
	m, err := loadManifest(manifestPath)
	if err != nil {
		return err
	}
	bc, err := broker.NewClient(m.Broker)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return serviceError(call(ctx, bc, m))
}

// serviceError says in plain words that the service is not there, or what it answered.
func serviceError(err error) error {
	if err == nil {
		return nil
	}
	if reason, fix := outage(err); reason != "" {
		return errors.New(reason + fix)
	}
	// The client ends the error of a refused request with the JSON body of the reply.
	if _, body, ok := strings.Cut(err.Error(), ": {"); ok {
		var reply struct{ Error string }
		if json.Unmarshal([]byte("{"+body), &reply) == nil && reply.Error != "" {
			return errors.New(reply.Error)
		}
	}
	return err
}

const restartHint = ". Restart it with: mcpscope service restart"

// outage says why the service cannot be reached, and how to change that. It returns nothing
// for an error that means something else.
func outage(err error) (reason, fix string) {
	switch {
	case notRunning(err):
		return "the MCPScope service is not running", ". Start it with: " + startCommand()
	case errors.Is(err, context.DeadlineExceeded):
		return "the MCPScope service does not answer", restartHint
	}
	return "", ""
}

// notRunning reports that nothing listens on the socket.
func notRunning(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)
}

// startCommand names what starts the service. A restart also starts one that is installed.
func startCommand() string {
	if serviceInstalled() {
		return "mcpscope service restart"
	}
	return "mcpscope service install"
}
