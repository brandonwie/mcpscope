package stdio

import (
	"bufio"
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

// One oversized line from a local server fails only that call, also when "id" stands at the end,
// and keeps the child process alive for subsequent calls.
func TestOversizedLineKeepsProcessAlive(t *testing.T) {
	dir := t.TempDir()
	huge := filepath.Join(dir, "huge.txt")
	if err := os.WriteFile(huge, []byte(strings.Repeat("x", maxLine+1024)), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
n=0
while read -r line; do
  id=${line#*\"id\":}
  id=${id%%,*}
  case "$line" in
    *notifications/*) continue;;
    *initialize*) printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id";;
    *huge_head*) printf '{"jsonrpc":"2.0","id":%s,"result":{"text":"' "$id"; cat "` + huge + `"; printf '"}}\n';;
    *huge_tail*) printf '{"jsonrpc":"2.0","result":{"text":"'; cat "` + huge + `"; printf '"},"id":%s}\n' "$id";;
    *) n=$((n+1)); printf '{"jsonrpc":"2.0","id":%s,"result":{"n":%d}}\n' "$id" "$n";;
  esac
done
`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := Start(ctx, exec.Command("/bin/sh", "-c", script), json.RawMessage("{}"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	checkCount := func(want string) {
		t.Helper()
		res, err := c.Call(ctx, Message{Method: "tools/call", Params: json.RawMessage(`{"name":"count"}`)})
		if err != nil || string(res.Result) != want {
			t.Fatalf("count got %s (%v), want %s", res.Result, err, want)
		}
	}
	checkCount(`{"n":1}`)
	for _, method := range []string{"huge_head", "huge_tail"} {
		if _, err := c.Call(ctx, Message{Method: method}); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("%s got %v, want ErrTooLarge", method, err)
		}
	}
	checkCount(`{"n":2}`)
}

func TestReadLineBoundary(t *testing.T) {
	const limit = 32
	exact := strings.Repeat("a", limit)
	over := strings.Repeat("b", limit+1)
	r := bufio.NewReaderSize(strings.NewReader(exact+"\r\n"+over+"\nok\n"), 16)
	line, _, err := readLine(r, limit)
	if err != nil || string(line) != exact {
		t.Fatalf("exact line: got %q (%v)", line, err)
	}
	if _, _, err := readLine(r, limit); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over line: got %v, want ErrTooLarge", err)
	}
	line, _, err = readLine(r, limit)
	if err != nil || string(line) != "ok" {
		t.Fatalf("line after oversized: got %q (%v)", line, err)
	}
}

// A local tool can write an answer in many chunks. The next request must
// still get its own answer, even when the oversized one had nested IDs.
func TestOversizedResponseKeepsItsIDAndDrainsTheLine(t *testing.T) {
	for _, size := range []int{257, 2 * oversizeCap} {
		for _, tc := range []struct{ before, after, want string }{
			{`{"meta":{"ids":[{"id":7}]},"id":19,"result":"`, `"}`, "19"},
			{`{"result":"`, `","id":"last"}`, `"last"`},
			{`{"result":"`, `"}`, ""},
		} {
			answer := tc.before + strings.Repeat("x", 6*oversizeCap) + tc.after
			r := bufio.NewReaderSize(strings.NewReader(answer+"\nnext\n"), size)
			head, tail, err := readLine(r, 2*oversizeCap)
			if !errors.Is(err, ErrTooLarge) || string(head) != answer[:oversizeCap] || string(tail) != answer[len(answer)-oversizeCap:] {
				t.Fatalf("buffer %d: lost the ends of the answer (%d, %d), error %v", size, len(head), len(tail), err)
			}
			if id := extractResponseID(head, tail); id != tc.want {
				t.Fatalf("buffer %d: matched ID %q, want %q", size, id, tc.want)
			}
			if next, _, err := readLine(r, 8); err != nil || string(next) != "next" {
				t.Fatalf("buffer %d: next answer %q (%v)", size, next, err)
			}
		}
	}
}
