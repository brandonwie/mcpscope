package stdio

import (
	"context"
	"os/exec"
	"sync/atomic"
	"testing"
)

// owner ends its context as soon as the process is gone, as the service does. Whoever asks for the context after the
// start gets it only then, as on a busy computer.
type owner struct {
	context.Context
	started atomic.Bool
	ended   chan struct{}
}

func (o *owner) Done() <-chan struct{} {
	if o.started.Load() {
		<-o.ended
	}
	return o.Context.Done()
}

// A command that ended at once told its reason only most of the time. Otherwise the agent read that it had stopped the
// request itself, and status said nothing.
func TestTheEndOfTheProcessIsTheReason(t *testing.T) {
	for range 20 {
		ctx, cancel := context.WithCancel(context.Background())
		o := &owner{Context: ctx, ended: make(chan struct{})}
		c, err := Start(o, exec.Command("sh", "-c", "exit 4"), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		o.started.Store(true)
		<-c.Done()
		cancel()
		close(o.ended)
		if err := c.StartError(); err == nil || err.Error() != "the command ended at once (exit status 4)" {
			t.Fatalf("the reason is %q", err)
		}
	}
}
