package stdio

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// notes is a command that writes down each message that it gets. Its start ends when there is no file "wait", and it
// answers a call only after it hears that the agent cancelled it.
const notes = `
while read -r line; do
  echo "$line" >> got
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/initialized*) continue;;
    *notifications/cancelled*) id=$call; answer='"too late"';;
    *tools/call*) call=$id; continue;;
    *'"initialize"'*) answer='{}'; while test -e wait; do sleep 0.02; done;;
    *) answer='"a list"';;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$answer"
done
`

type noted struct {
	*Client
	t   *testing.T
	dir string
}

func startNotes(t *testing.T, wait bool) *noted {
	t.Helper()
	c := &noted{t: t, dir: t.TempDir()}
	if wait {
		c.write("wait")
	}
	cmd := exec.Command("/bin/sh", "-c", notes)
	cmd.Dir = c.dir
	client, err := Start(context.Background(), cmd, json.RawMessage("{}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Client = client
	return c
}

func (c *noted) write(name string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, name), nil, 0o600); err != nil {
		c.t.Fatal(err)
	}
}

// got returns the messages with this text.
func (c *noted) got(text string) (lines []string) {
	all, _ := os.ReadFile(filepath.Join(c.dir, "got"))
	for line := range strings.Lines(string(all)) {
		if strings.Contains(line, text) {
			lines = append(lines, strings.TrimSpace(line))
		}
	}
	return lines
}

func (c *noted) waitFor(text string) {
	c.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); len(c.got(text)) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			c.t.Fatalf("the command never got %s", text)
		}
	}
}

// ask makes a request that the command answers at once. After that, the command has read all that came before.
func (c *noted) ask() {
	c.t.Helper()
	reply, err := c.Call(c.t.Context(), Message{ID: json.RawMessage(`"list"`), Method: "tools/list"})
	if err != nil {
		c.t.Fatal(err)
	}
	if string(reply.ID) != `"list"` || string(reply.Result) != `"a list"` {
		c.t.Errorf("a request got the answer %+v", reply)
	}
}

// call calls a tool as request 7 of an agent.
func (c *noted) call(calls *Calls) <-chan error {
	ctx, done := calls.Begin(c.t.Context(), json.RawMessage("7"))
	ended := make(chan error, 1)
	go func() {
		_, err := c.Call(ctx, Message{ID: json.RawMessage("7"), Method: "tools/call", Params: json.RawMessage(`{"name":"write"}`)})
		done()
		ended <- err
	}()
	return ended
}

func isCancelled(t *testing.T, ended <-chan error) {
	t.Helper()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("a cancelled call ends with %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("a cancelled call goes on")
	}
}

// A person can stop a call while the command still starts. The tool must not run after that.
func TestACallThatIsCancelledDuringTheStart(t *testing.T) {
	c, calls := startNotes(t, true), new(Calls)
	c.waitFor("initialize")
	ended := c.call(calls)
	calls.Cancel(json.RawMessage(`{"requestId":8}`))
	select {
	case err := <-ended:
		t.Fatalf("the end of another request ends this one: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	calls.Cancel(json.RawMessage(`{"requestId":7}`))
	isCancelled(t, ended)
	if err := os.Remove(filepath.Join(c.dir, "wait")); err != nil {
		t.Fatal(err)
	}
	c.ask()
	if got := c.got("tools/call"); len(got) != 0 {
		t.Errorf("the tool ran all the same: %s", got)
	}
	if got := c.got("cancelled"); len(got) != 0 {
		t.Errorf("the command hears of a request that it does not know: %s", got)
	}
}

// A command that is ready takes a message at once, and then the end of the call must count first.
func TestACommandGetsNoCallThatHasEnded(t *testing.T) {
	c := startNotes(t, false)
	c.ask() // now it waits for the next message
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range 50 {
		if _, err := c.Call(ctx, Message{Method: "tools/call"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	}
	c.ask()
	if got := c.got("tools/call"); len(got) != 0 {
		t.Errorf("%d of 50 calls ran after their end", len(got))
	}
}

// A command that hears of a cancelled call need not answer it any more. So nothing may wait for that answer, and one
// that comes all the same is for nobody.
func TestACallThatIsCancelledWhileItRuns(t *testing.T) {
	c, calls := startNotes(t, false), new(Calls)
	ended := c.call(calls)
	c.waitFor("tools/call")
	calls.Cancel(json.RawMessage(`{"requestId": 7 ,"reason":"the person stopped it"}`))
	isCancelled(t, ended)
	c.ask()
	var call, end struct {
		ID     int
		Params struct {
			RequestID int
			Reason    string
		}
	}
	_ = json.Unmarshal([]byte(c.got("tools/call")[0]), &call)
	if got := c.got("cancelled"); len(got) != 1 || json.Unmarshal([]byte(got[0]), &end) != nil ||
		end.Params.RequestID != call.ID || end.Params.Reason != "the person stopped it" {
		t.Errorf("the command knows the call as %d and hears %s", call.ID, got)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pending) != 0 || len(calls.open) != 0 {
		t.Errorf("%d requests still wait at the command, and %d at the agent", len(c.pending), len(calls.open))
	}
}

// An agent that uses an ID once more can cancel the second request, also when the first one ends only then.
func TestAnIDThatComesTwice(t *testing.T) {
	calls := new(Calls)
	_, endFirst := calls.Begin(t.Context(), json.RawMessage(`"a"`))
	second, endSecond := calls.Begin(t.Context(), json.RawMessage(`"a"`))
	defer endSecond()
	endFirst()
	if second.Err() != nil {
		t.Fatal("the end of the first request ends the second one")
	}
	for _, params := range []string{``, `null`, `[]`, `{}`, `{"requestId":null}`, `{"requestId":"b"}`} {
		if calls.Cancel(json.RawMessage(params)); second.Err() != nil {
			t.Fatalf("%q ends the request", params)
		}
	}
	if calls.Cancel(json.RawMessage(`{"requestId":"a"}`)); second.Err() == nil {
		t.Error("nobody can cancel the second request")
	}
}
