package stdioshim

import (
	"bufio"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// A number in JSON has no limit, but a float64 rounds it from 2^53 on. So the shim passes on each
// number as it is: in a request, in an answer and in what the server asks the agent.
func TestNumbersPassTheShimUnchanged(t *testing.T) {
	dir := t.TempDir()
	o := Options{ManifestPath: filepath.Join(dir, "manifest.json"), StateDir: dir, Socket: filepath.Join(dir, "no-service"), Repo: "web-app", Server: "postgres-local", Command: []string{"sh", "-c", `
read -r init
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read -r initialized
read -r call
echo '{"jsonrpc":"2.0","id":9007199254740993,"method":"roots/list","params":{"at":18446744073709551616}}'
read -r roots
printf '{"jsonrpc":"2.0","id":2,"result":{"call":%s,"roots":%s}}\n' "$call" "$roots"
read -r end
`}}
	m := &manifest.Manifest{SchemaVersion: manifest.SchemaVersion, Broker: manifest.DefaultBroker(),
		Servers: map[string]manifest.ServerConfig{"postgres-local": {Transport: "stdio", Command: "sh"}},
		Repos:   map[string]manifest.RepoConfig{"web-app": {Path: dir, Servers: map[string]manifest.ServerToggle{"postgres-local": {Enabled: true}}}},
	}
	if err := manifest.Save(o.ManifestPath, m); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	in, write := io.Pipe()
	out, send := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		err := Run(ctx, o, in, send)
		send.Close()
		in.Close()
		ended <- err
	}()
	answers := bufio.NewScanner(out)
	say := func(line, want string) {
		t.Helper()
		if _, err := io.WriteString(write, line+"\n"); err != nil {
			t.Fatal(err)
		}
		if !answers.Scan() || !strings.Contains(answers.Text(), want) {
			t.Fatalf("got %s\nwant %s", answers.Text(), want)
		}
	}
	const (
		call  = `"method":"tools/call","params":{"name":"query","arguments":{"id":9007199254740993,"price":0.10000000000000000001}}}`
		roots = `{"jsonrpc":"2.0","id":9007199254740993,"result":{"roots":[18446744073709551616]}}`
	)
	say(`{"jsonrpc":"2.0","id":9007199254740995,"method":"initialize","params":{}}`, `"id":9007199254740995,`)
	say(`{"jsonrpc":"2.0","id":9007199254740997,`+call, `{"jsonrpc":"2.0","id":9007199254740993,"method":"roots/list","params":{"at":18446744073709551616}}`)
	say(roots, `{"jsonrpc":"2.0","id":9007199254740997,"result":{"call":{"jsonrpc":"2.0","id":2,`+call+`,"roots":`+roots+`}}`)
	write.Close()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}
