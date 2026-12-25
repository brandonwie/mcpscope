package stdio

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"testing"
	"time"
)

// A command that is gone must say how it ended, because that is all that a person learns about it.
func TestWhyACommandEnded(t *testing.T) {
	const (
		ask    = "read -r line; "
		answer = `printf '{"jsonrpc":"2.0","id":1,"result":{}}\n'; read -r line; `
	)
	for name, tc := range map[string]struct{ script, want string }{
		"at once":           {"exit 3", "the command ended at once (exit status 3)"},
		"at once, killed":   {"kill -9 $$", "the command ended at once (signal: killed)"},
		"without a session": {ask + `printf '{"jsonrpc":"2.0","id":1,"error":{"code":-1,"message":"no license"}}\n'; sleep 5`, "the command refused to start a session: no license"},
		"during a request":  {ask + answer + ask + "exit 4", "the command ended (exit status 4)"},
		"silent":            {ask + answer + "exec >&-; sleep 5", "the command closed its output"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			c, err := Start(ctx, exec.Command("/bin/sh", "-c", tc.script), json.RawMessage("{}"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			for range 2 { // the second request finds the same reason
				if _, err := c.Call(ctx, Message{Method: "tools/list"}); err == nil || err.Error() != tc.want {
					t.Fatalf("got %v, want %q", err, tc.want)
				}
			}
		})
	}
}

// The error is there also when nobody asked the command for anything.
func TestCommandThatNeverAnswers(t *testing.T) {
	was := startLimit
	defer func() { startLimit = was }()
	startLimit = 50 * time.Millisecond
	c, err := Start(context.Background(), exec.Command("/bin/sh", "-c", "sleep 5"), json.RawMessage("{}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	<-c.Done()
	if err := c.StartError(); !errors.Is(err, errNoAnswer) {
		t.Errorf("got %v", err)
	}
}

// Somebody who stops the command knows why.
func TestStoppedCommandIsNoFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := Start(ctx, exec.Command("/bin/sh", "-c", "sleep 5"), json.RawMessage("{}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := c.Call(context.Background(), Message{Method: "tools/list"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
