package daemon

import (
	"cmp"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
)

// This file contacts a remote server again that failed. A laptop that starts or wakes up has no
// network for a moment. Without another request, each server would then stay a problem in the
// status until an agent uses it.

const (
	firstPause   = 5 * time.Second
	longestPause = 10 * time.Minute
	longestCheck = 20 * time.Second // for one answer, because a list can have many pages
	// A timer stands still while the computer sleeps. So as long as a try is planned, the loop looks
	// at the time of day at least this often.
	longestNap = time.Minute
)

// retries plans the next try for each remote server that failed or kept an agent waiting. Without a
// plan nothing runs.
type retries struct {
	mu    sync.Mutex // taken before Daemon.mu, so call no method while holding that lock
	plans map[string]*plan
	wake  chan struct{}
	// For tests. Zero stands for firstPause, longestPause and longestCheck.
	first, longest, limit time.Duration
}

// plan is the next try for one server.
type plan struct {
	pause     time.Duration
	last, due time.Time
	notBefore time.Time // the server asked for this time without requests
	silent    bool      // an agent waited in vain, and no error says why
	running   bool
}

// wait puts the next try after a pause. Servers often fail together, so each pause is a little
// different.
func (p *plan) wait(pause time.Duration) {
	p.pause, p.last = pause, time.Now().Round(0) // the time of day, which also passes during sleep
	p.schedule(p.last.Add(pause*4/5 + rand.N(pause*2/5)))
}

func (p *plan) schedule(due time.Time) {
	p.due = due
	if due.Before(p.notBefore) {
		p.due = p.notBefore
	}
}

// failed plans a try for server id, unless there is a plan already. The server gets no request from
// a try before rest is over.
func (r *retries) failed(id string, rest time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.planLocked(id)
	if rest > 0 {
		p.notBefore = time.Now().Round(0).Add(rest)
		p.schedule(p.due)
	}
	r.wakeLoop()
}

// gaveUp plans a try for server id because an agent waited for it in vain. Somebody who stops a
// request at once says nothing about the server.
func (r *retries) gaveUp(id string, waited time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if waited < cmp.Or(r.first, firstPause) {
		return
	}
	r.planLocked(id).silent = true
	r.wakeLoop()
}

func (r *retries) planLocked(id string) *plan {
	p := r.plans[id]
	if p == nil {
		p = new(plan)
		p.wait(cmp.Or(r.first, firstPause))
		if r.plans == nil {
			r.plans = map[string]*plan{}
		}
		r.plans[id] = p
	}
	return p
}

// answered drops the plan for server id after a request that worked. The network may be back, so
// the other servers are due at once. A server that comes and goes must not cause more than that, so
// each of them still gets its first pause.
func (r *retries) answered(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.plans[id] == nil {
		return
	}
	delete(r.plans, id)
	for _, p := range r.plans {
		if soon := p.last.Add(cmp.Or(r.first, firstPause)); soon.Before(p.due) {
			p.schedule(soon)
		}
	}
	r.wakeLoop()
}

func (r *retries) wakeLoop() {
	select {
	case r.wake <- struct{}{}:
	default: // it wakes up already, or it did not start yet
	}
}

// keepTrying runs until the daemon stops.
func (d *Daemon) keepTrying() {
	r := &d.proxy.retries
	wake := make(chan struct{}, 1)
	r.mu.Lock()
	r.wake = wake
	r.mu.Unlock()
	for {
		var alarm <-chan time.Time
		if nap := d.tryDue(); nap > 0 {
			alarm = time.After(nap)
		}
		select {
		case <-d.root.Done():
			return
		case <-wake:
		case <-alarm:
		}
	}
}

// tryDue starts the tries that are due. It returns how long the loop can sleep, or zero when it can
// sleep until something fails.
func (d *Daemon) tryDue() (nap time.Duration) {
	r := &d.proxy.retries
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().Round(0)
	for id, p := range r.plans {
		if p.running {
			continue // it wakes the loop at its end
		}
		if p.last.After(now) { // the system clock moved backward, so replan from now
			if rest := p.notBefore.Sub(p.last); rest > 0 {
				p.notBefore = now.Add(min(rest, time.Hour))
			} else {
				p.notBefore = time.Time{}
			}
			p.wait(p.pause)
		} else if !p.notBefore.IsZero() && p.notBefore.After(now.Add(time.Hour)) {
			p.notBefore = now.Add(time.Hour)
			p.schedule(p.due)
		}
		useful, wanted := d.mayTry(id, p.silent)
		left := p.due.Sub(now)
		switch {
		case !useful:
			delete(r.plans, id)
			continue
		case wanted && left <= 0:
			p.running = true
			go d.try(id, p)
			continue
		case !wanted: // until somebody turns the server on
			left = longestNap
		}
		nap = min(cmp.Or(nap, longestNap), left)
	}
	return nap
}

func (d *Daemon) try(id string, p *plan) {
	d.warm(id)
	r := &d.proxy.retries
	r.mu.Lock()
	defer r.mu.Unlock()
	p.running = false
	p.wait(min(2*p.pause, cmp.Or(r.longest, longestPause)))
	r.wakeLoop()
}

// mayTry reports whether a request can clear or find the problem of server id, and whether anybody
// wants that. A silent server can have a problem that no error tells, and of a new one nobody knows
// yet whether it needs a sign-in. A request is no use for a local server, whose process runs only for
// an agent, or while the server waits for a person to sign in. Nobody wants it while no repository
// has the server on.
func (d *Daemon) mayTry(id string, silent bool) (useful, wanted bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	st := d.states[id]
	if st == nil || d.kills[id] {
		return false, false
	}
	_, unknown := d.withoutSignIn(id, st.srv)
	if !unknown && !d.auth[id].ok {
		return false, false
	}
	st.mu.Lock()
	last := st.lastError
	useful = unknown || (silent || failure.Matters(last, st.connected, st.toolCount)) && !failure.SignInRefused(last) && !failure.KeyRefused(last)
	st.mu.Unlock()
	for key, g := range d.grants {
		// The agents of a read-only repository do not use the service.
		if key.server == id && g.enabled && len(d.manifest.Repos[key.repo].Vendors) > 0 {
			return useful, true
		}
	}
	return useful, false
}

// warm asks server id for its tools without an agent, so it is no activity.
func (d *Daemon) warm(id string) { _ = d.warmUpstreamTools(d.root, id) }

// checkTime is how long a request may take that no agent waits for.
func (d *Daemon) checkTime() time.Duration {
	r := &d.proxy.retries
	r.mu.Lock()
	defer r.mu.Unlock()
	return cmp.Or(r.limit, longestCheck)
}
