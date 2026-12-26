package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// sameAccount tells whether a sign-in to a server is still the right one after a change of the settings.
func sameAccount(a, b manifest.ServerConfig) bool {
	return a.URL == b.URL && a.Account == b.Account && a.EffectiveAuthTier() == b.EffectiveAuthTier()
}

// stillHas looks for server id in the file, because a command can change it a moment before the service looks at it again. While
// nobody can read the file, the service goes on with the servers that it has.
func (d *Daemon) stillHas(id string, srv manifest.ServerConfig) bool {
	m, err := manifest.Load(d.opts.ManifestPath)
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	for name, now := range m.Servers {
		if now.EffectiveBrokerID(name) == id && sameAccount(now, srv) {
			return true
		}
	}
	return false
}

func refusedPath(stateDir string) string { return filepath.Join(stateDir, "state", "refused.json") }

// setRefused keeps the stamp of a refused sign-in, or forgets the refusal with zero. A new sign-in
// has another stamp, so a refusal ends with it.
//
// The vault keeps a sign-in that its server does not accept any more, because the server can be
// wrong, and the last error goes away with a pause or a restart. So `mcpscope status` reads this file
// to know who has to sign in again. Without the file it learns that from the next request.
func (d *Daemon) setRefused(id string, stamp int64) {
	if d.proxy.refused.set(refusedPath(d.opts.StateDir), id, stamp) {
		d.events.publish(topicAuth) // after the write, because its readers look at the file
	}
}

// learned is what the service found out about its servers. It is also in a small file below state/,
// for the time after a restart.
type learned[V comparable] struct {
	mu     sync.Mutex
	values map[string]V // by server ID
}

func (l *learned[V]) get(path, id string) V {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.readLocked(path)
	return l.values[id]
}

// set reports whether it changed anything. The zero value forgets the server. The service can find
// out all of it again, so an error of the disk is no failure. It makes only state/ itself: when somebody
// removed the whole folder of MCPScope, that must not come back.
func (l *learned[V]) set(path, id string, value V) (changed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.readLocked(path)
	if l.values[id] == value {
		return false
	}
	l.values[id] = value
	if value == *new(V) {
		delete(l.values, id)
	}
	raw, _ := json.Marshal(l.values)
	if dir := filepath.Dir(path); os.Mkdir(dir, 0o700) == nil {
		_ = manifest.PrivateDir(dir)
	}
	if err := os.WriteFile(path+".new", raw, 0o600); err == nil {
		_ = os.Rename(path+".new", path)
	}
	return true
}

func (l *learned[V]) readLocked(path string) {
	if l.values != nil {
		return
	}
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &l.values)
	}
	if l.values == nil {
		l.values = map[string]V{}
	}
}
