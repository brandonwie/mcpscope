package daemon

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
)

// An agent reads the key of MCPScope in its config file when it starts. When MCPScope has another key
// since then, the service refuses each request of this agent, and the agent only says that its servers
// failed. So the service remembers in which repositories that happened, and the status says what helps.
// It never keeps the key.

// oldKeyTime is how long a refused request counts when no other one comes after it. The agent can be
// closed by then, and nobody tells the service.
const oldKeyTime = 24 * time.Hour

// noteKey remembers whether the key of a request was right, for the repository in its address. A program
// that only looks for open ports has no key, and a check of MCPScope is not an agent.
func (d *Daemon) noteKey(r *http.Request, right bool) {
	slug, ok := manifest.ParseGatewayPath(r.URL.Path)
	if !ok {
		slug, _, _ = manifest.ParseBrokerPath(r.URL.Path)
	}
	if slug == "" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || bypassed(r) {
		return
	}
	d.mu.RLock()
	news := !right || d.hasOldKeyLocked(slug)
	d.mu.RUnlock()
	if !news { // as for nearly every request
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, known := d.manifest.Repos[slug]; !known {
		return
	}
	if d.hasOldKeyLocked(slug) == right {
		d.events.publish(topicConfig)
	}
	if d.oldKeys == nil {
		d.oldKeys = map[string]time.Time{}
	}
	if right {
		delete(d.oldKeys, slug)
	} else {
		d.oldKeys[slug] = time.Now().Round(0)
	}
}

// hasOldKeyLocked reports whether the last request of a repository came with an old key. It needs d.mu
// for reading.
func (d *Daemon) hasOldKeyLocked(slug string) bool {
	t := d.oldKeys[slug]
	if t.IsZero() {
		return false
	}
	age := time.Now().Round(0).Sub(t.Round(0))
	return age >= 0 && age < oldKeyTime
}

// ageOldKeys tells the clients when an old key does not count any more.
func (d *Daemon) ageOldKeys() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for slug := range d.oldKeys {
		if !d.hasOldKeyLocked(slug) {
			delete(d.oldKeys, slug)
			d.events.publish(topicConfig)
		}
	}
}

// oldKeysLocked lists these repositories for the status. It needs d.mu for reading, too.
func (d *Daemon) oldKeysLocked() []broker.OldKey {
	list := []broker.OldKey{}
	for _, slug := range slices.Sorted(maps.Keys(d.oldKeys)) {
		if d.hasOldKeyLocked(slug) {
			list = append(list, broker.OldKey{Repo: slug, Last: d.oldKeys[slug]})
		}
	}
	return list
}
