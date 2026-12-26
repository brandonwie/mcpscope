package stdioshim

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

const (
	initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`
	listTools  = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	// exports is a server that writes a message before its first answer. It waits for the file "go", but not forever.
	exports = `
read -r init
: > received-init
i=0
while [ ! -e go ] && [ "$i" -lt 600 ]; do i=$((i+1)); sleep 0.1; done
echo '{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"ready"}}'
echo '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-11-25","instructions":"Run export as a task.","serverInfo":{"name":"exports","version":"1"},"capabilities":{"tools":{},"resources":{"subscribe":true},"logging":{},"completions":{},"tasks":{"requests":{"tools":{"call":{}}}}}}}'
read -r initialized
read -r list
echo '{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"look","description":"<9007199254740993>"},{"name":"export","execution":{"taskSupport":"required"}},{"name":"count","execution":{"taskSupport":"optional"}}],"nextCursor":"b"}}'
read -r wait
`
)

// shimFor runs a shim for an agent, in the folder of the test. The settings have the server on.
func shimFor(t *testing.T, script string) (send func(line string), next func() stdio.Message, turnOff func()) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	path := filepath.Join(dir, "manifest.json")
	save := func(on bool) {
		t.Helper()
		if err := manifest.Save(path, &manifest.Manifest{
			SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
			Servers: map[string]manifest.ServerConfig{"playwright": {Transport: "stdio", Command: "sh"}},
			Repos:   map[string]manifest.RepoConfig{"web-app": {Path: dir, Servers: map[string]manifest.ServerToggle{"playwright": {Enabled: on}}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	save(true)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	in, write := io.Pipe()
	out, answers := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		ended <- Run(ctx, Options{Repo: "web-app", Server: "playwright", ManifestPath: path, StateDir: dir, Socket: "none", Command: []string{"sh", "-c", script}}, in, answers)
		answers.Close()
	}()
	t.Cleanup(func() { cancel(); out.Close(); <-ended })
	lines := bufio.NewScanner(out)
	send = func(line string) {
		t.Helper()
		if _, err := fmt.Fprintln(write, line); err != nil {
			t.Fatal(err)
		}
	}
	next = func() (msg stdio.Message) {
		t.Helper()
		if !lines.Scan() || json.Unmarshal(lines.Bytes(), &msg) != nil {
			t.Fatalf("no message: %q", lines.Text())
		}
		return msg
	}
	return send, next, func() { t.Helper(); save(false) }
}

// go lets the server exports answer.
func letItAnswer(t *testing.T) {
	t.Helper()
	if err := os.WriteFile("go", nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func names(t *testing.T, list json.RawMessage) string {
	t.Helper()
	var page struct {
		Tools      []struct{ Name, Description string }
		NextCursor string
	}
	if err := json.Unmarshal(list, &page); err != nil {
		t.Fatalf("%s: %v", list, err)
	}
	text := ""
	for _, tool := range page.Tools {
		text += tool.Name + tool.Description + " "
	}
	return text + page.NextCursor
}

// The shim answered for the server, so nobody read its instructions. An agent may only use what a server names in this
// answer, so a tool that runs only as a task was there and could not be called.
func TestTheAgentHearsWhatTheServerSaysAboutItself(t *testing.T) {
	send, next, _ := shimFor(t, exports)
	letItAnswer(t)
	send(initialize)
	hello := next()
	for _, want := range []string{
		`"instructions":"Run export as a task."`, `"logging":{}`, `"completions":{}`, `"tasks":{"requests":{"tools":{"call":{}}}}`,
		`"resources":{"subscribe":true}`, `"prompts":{}`, `"tools":{"listChanged":true}`, `"name":"playwright (MCPScope)"`, `"cacheable":false`,
	} {
		if !strings.Contains(string(hello.Result), want) {
			t.Errorf("no %s in %s", want, hello.Result)
		}
	}
	if msg := next(); msg.Method != "notifications/message" {
		t.Errorf("the message of the server is gone: %+v", msg)
	}
	send(listTools)
	if got := names(t, next().Result); got != "look<9007199254740993> export count b" {
		t.Errorf("tools %s", got)
	}
}

// An agent waits only so long for a server that starts slowly. It did not hear of tasks then.
func TestASlowServerDoesNotHoldUpTheAgent(t *testing.T) {
	defer func(limit time.Duration) { helloLimit = limit }(helloLimit)
	helloLimit = 10 * time.Millisecond
	send, next, _ := shimFor(t, exports)
	send(initialize)
	if hello := string(next().Result); !strings.Contains(hello, `"prompts":{}`) || strings.Contains(hello, "tasks") {
		t.Errorf("got %s", hello)
	}
	send(listTools)
	letItAnswer(t)
	if msg := next(); msg.Method != "notifications/message" {
		t.Errorf("the message of the server is gone: %+v", msg)
	}
	if got := names(t, next().Result); got != "look<9007199254740993> count b" {
		t.Errorf("tools %s", got)
	}
}

// The agent gets a good answer all the same. Else it leaves the server out, and never hears when it is on again.
func TestTheServerIsTurnedOffBeforeItAnswers(t *testing.T) {
	defer func(limit time.Duration) { helloLimit = limit }(helloLimit)
	helloLimit = time.Hour
	send, next, turnOff := shimFor(t, exports)
	send(initialize)
	// Writing to the pipe only tells us that the shim read the line. If it has not
	// read the initial settings yet, off can be the first state and there is no
	// change to announce. Wait for the child to receive initialize before switching.
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat("received-init"); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("the server did not receive initialize")
		}
		time.Sleep(10 * time.Millisecond)
	}
	turnOff()
	if hello := next(); string(hello.ID) != "1" || !strings.Contains(string(hello.Result), `"tools":{"listChanged":true}`) {
		t.Errorf("got %+v", hello)
	}
	if msg := next(); msg.Method != "notifications/tools/list_changed" {
		t.Errorf("got %+v", msg)
	}
	send(listTools)
	if got := string(next().Result); got != `{"tools":[]}` {
		t.Errorf("tools %s", got)
	}
}

// The process can finish a write and exit in the middle of its reply.
func TestShimLosesTheAnswerToACall(t *testing.T) {
	send, next, _ := shimFor(t, `
read -r init
echo '{"jsonrpc":"2.0","id":1,"result":{"capabilities":{"tools":{}}}}'
read -r initialized
read -r call
printf '{"jsonrpc":"2.0","id":2,"result":'
exit 3
`)
	send(initialize)
	next()
	send(`{"jsonrpc":"2.0","id":"write","method":"tools/call","params":{"name":"publish"}}`)
	if got := next(); string(got.ID) != `"write"` || !strings.Contains(string(got.Error), "may have worked") {
		t.Errorf("the agent gets %+v", got)
	}
}
