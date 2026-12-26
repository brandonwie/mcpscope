package stdio

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
)

// Calls are the requests of one agent that have no answer yet, by the ID that the agent gave them. The agent can cancel
// each of them, also while its server still starts. The zero value is ready.
type Calls struct {
	mu   sync.Mutex
	open map[string]*pendingCall
}

type pendingCall struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

// cancelled is why the context of a request ended that the agent cancelled. It has the params of the notification.
type cancelled struct{ params map[string]json.RawMessage }

// It counts as context.Canceled everywhere, because net/http returns it in the place of that.
func (*cancelled) Error() string { return context.Canceled.Error() }
func (*cancelled) Unwrap() error { return context.Canceled }

// Begin returns the context of request id, which ends when the agent cancels the request. done forgets the request.
func (c *Calls) Begin(ctx context.Context, id json.RawMessage) (_ context.Context, done func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	key, call := string(bytes.TrimSpace(id)), &pendingCall{cancel, make(chan struct{})}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.open == nil {
		c.open = map[string]*pendingCall{}
	}
	c.open[key] = call
	return ctx, func() {
		cancel(nil)
		close(call.done)
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.open[key] == call { // else the agent used the ID once more
			delete(c.open, key)
		}
	}
}

// Cancel asks the named call to stop. The channel closes when it has finished handling the cancellation.
// For a call that is already gone, Cancel returns nil.
func (c *Calls) Cancel(params json.RawMessage) <-chan struct{} {
	var why cancelled
	if json.Unmarshal(params, &why.params) != nil {
		return nil
	}
	c.mu.Lock()
	call := c.open[string(bytes.TrimSpace(why.params["requestId"]))]
	c.mu.Unlock()
	if call == nil {
		return nil
	}
	call.cancel(&why)
	return call.done
}
