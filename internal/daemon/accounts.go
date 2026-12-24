package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// refusedAccounts remembers the sign-ins that their server does not accept any more. The vault
// keeps such tokens, because the server can be wrong, and the last error goes away with a pause or
// a restart. So `mcpscope status` reads this file to know who has to sign in again.
type refusedAccounts struct {
	mu     sync.Mutex
	stamps map[string]int64 // the credentialStamp of the refused sign-in, by server ID
}

func refusedPath(stateDir string) string { return filepath.Join(stateDir, "state", "refused.json") }

// setRefused keeps the stamp of a refused sign-in, or forgets the refusal with zero. A new sign-in
// has another stamp, so a refusal ends with it.
func (d *Daemon) setRefused(id string, stamp int64) {
	if d.proxy.refused.set(d.opts.StateDir, id, stamp) {
		d.events.publish(topicAuth) // after the write, because its readers look at the file
	}
}

// set reports whether it changed anything. Without the file, status learns a refusal from the next
// request, so an error of the disk is no failure of this one.
func (r *refusedAccounts) set(stateDir, id string, stamp int64) (changed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	path := refusedPath(stateDir)
	if r.stamps == nil {
		if raw, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(raw, &r.stamps)
		}
		if r.stamps == nil {
			r.stamps = map[string]int64{}
		}
	}
	if r.stamps[id] == stamp {
		return false
	}
	r.stamps[id] = stamp
	if stamp == 0 {
		delete(r.stamps, id)
	}
	raw, _ := json.Marshal(r.stamps)
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path+".new", raw, 0o600); err == nil {
		_ = os.Rename(path+".new", path)
	}
	return true
}
