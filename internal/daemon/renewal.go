package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/oauth"
)

const (
	// renewalGrace is how long the end of the service waits for a token server, and then for the key
	// store. The app and the commands wait about 5 seconds for the end of the service.
	renewalGrace = 4 * time.Second

	saveAgain  = time.Second      // the pause before the next try to write a renewed sign-in
	saveNotice = 10 * time.Second // the time without success after which a person learns of it
)

// renewal returns the context for a request that can renew a sign-in. A token server can replace the
// old tokens as soon as it has that request, so without its answer the sign-in is lost. An agent that
// gives up does not end it, and Shutdown waits for done, but not much longer than grace. When the new
// tokens did not get into the key store, done leaves the rest of the work to the saver.
func (d *Daemon) renewal(grace time.Duration) (ctx context.Context, done func(), err error) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if err := d.root.Err(); err != nil {
		return nil, nil, err
	}
	d.bridgeWG.Add(1)
	life, end := context.WithCancel(context.Background())
	stop := context.AfterFunc(d.root, func() { time.AfterFunc(grace, end) })
	ctx, cancel := context.WithTimeout(life, 30*time.Second)
	finish := func() {
		stop()
		end()
		d.bridgeWG.Done()
	}
	return ctx, func() {
		cancel()
		if !d.proxy.saver.start(d.oauth.Store) {
			finish()
			return
		}
		go func() {
			defer finish()
			d.saveRenewed(life)
		}()
	}, nil
}

// saver is the goroutine that brings renewed sign-ins into the key store when that did not work at
// once, for example because another process has its lock. One is enough for all servers.
type saver struct {
	mu     sync.Mutex
	runs   bool
	notice time.Duration // for tests. Zero stands for saveNotice.
}

// start reports whether the caller has to be the saver: there is work, and nobody does it.
func (s *saver) start(store *oauth.Store) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs || !store.Unsaved() {
		return false
	}
	s.runs = true
	return true
}

// stop reports whether the saver can go. A renewal at the same moment is either still work for this
// one, or it finds that nobody runs and starts the next one.
func (s *saver) stop(store *oauth.Store, ended bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs = !ended && store.Unsaved()
	return !s.runs
}

// saveRenewed is the work of the saver. The new tokens are lost when the service ends before they are
// in the key store, so a person learns of it, from the activity or at the end from the log.
func (d *Daemon) saveRenewed(life context.Context) {
	store, started, told := d.oauth.Store, time.Now(), map[string]bool{}
	for ended := false; ; {
		select {
		case <-life.Done():
			ended = true // after one last try
		case <-time.After(saveAgain):
		}
		servers, err := store.SaveRenewed()
		late := time.Since(started) > cmp.Or(d.proxy.saver.notice, saveNotice)
		for _, id := range servers {
			row := ActivityEvent{Server: id, Method: "sign-in/save", StatusCode: http.StatusOK}
			switch {
			case err != nil && ended:
				fmt.Fprintln(os.Stderr, "mcpscope:", d.unsaved(id, err))
			case err != nil && late && !told[id]:
				told[id] = true
				row.StatusCode, row.Error, row.Reason = http.StatusInternalServerError, err.Error(), d.unsaved(id, err)
				d.recordActivity(row)
			case err == nil && told[id]:
				delete(told, id)
				d.recordActivity(row)
			}
		}
		if d.proxy.saver.stop(store, ended) {
			return
		}
	}
}

// unsaved says why the new tokens of server id are only in memory, and what a person can do.
func (d *Daemon) unsaved(id string, err error) string {
	name, why := d.describe(id).Name, err.Error()
	cause := "The service could not save the new sign-in of " + name + " yet: "
	switch {
	case errors.As(err, new(oauth.Damage)): // it says what helps
		return cause + why
	case errors.Is(err, oauth.ErrBusy): // its advice is for a person who waits
		why = "another mcpscope command uses the key store"
	}
	return failure.Words{Cause: cause + why,
		Fix: "If the service stops before that works, sign in again", Command: "mcpscope login " + name}.String()
}
