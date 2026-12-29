package broker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// maxEventLine bounds one line of the event stream. The daemon cuts every text that it
// puts in an event, so a longer line does not come from a healthy daemon.
const maxEventLine = 1 << 20

// maxSilence is how long the stream can stay without a line. The daemon sends a ping every 15
// seconds, so one that says nothing for longer than two of them hangs. A test makes it shorter.
var maxSilence = 35 * time.Second

// Event is one message of the daemon's change stream (GET /api/v1/events).
type Event struct {
	Type       string         `json:"type"` // "hello", "change", "activity", or "offline" from `mcpscope events`
	Time       time.Time      `json:"time"`
	Revision   uint64         `json:"revision,omitempty"`
	InstanceID string         `json:"instance_id,omitempty"`
	Version    string         `json:"version,omitempty"`
	Commit     string         `json:"commit,omitempty"`
	Topics     []string       `json:"topics,omitempty"`
	Activity   *ActivityEvent `json:"activity,omitempty"`
	Error      string         `json:"error,omitempty"`
}

// DaemonInfo is the reply of GET /healthz.
type DaemonInfo struct {
	SupportsGlobal bool   `json:"supports_global,omitempty"`
	Version        string `json:"version"`
	Commit         string `json:"commit,omitempty"`
	InstanceID     string `json:"instance_id"`
	Revision       uint64 `json:"revision,omitempty"`

	Unwritten   []Unwritten  `json:"unwritten,omitempty"`
	ConfigFiles []ConfigFile `json:"config_files,omitempty"`
	OldKeys     []OldKey     `json:"old_keys,omitempty"`
}

// OldKey says that an agent of a repository came with a key that MCPScope does not have any more.
type OldKey struct {
	Repo string    `json:"repo"`
	Last time.Time `json:"last"`
}

// Unwritten says that a repository misses config files, which the daemon could not write, or that it still has some that
// nobody uses any more, and the daemon could not take them away.
type Unwritten struct {
	Repo    string `json:"repo"`
	Folders int    `json:"folders"`          // how many of its folders this is about, 0 when that is not known
	Problem string `json:"problem"`          // the first one
	Repair  string `json:"repair,omitempty"` // the command for it, when there is one
	Effect  string `json:"effect,omitempty"` // what the command does besides that, and what it needs
	// In so many files Git sees the access token of MCPScope. Then Problem is about the first of them.
	Exposed int `json:"exposed,omitempty"`
	// Codex misses its file in one of these folders, or nobody knows which files are missing.
	Codex bool `json:"codex,omitempty"`
}

// ConfigFile is one that is not as the settings want it: `mcpscope render --check` complains about it too. Something changed it
// after MCPScope wrote it, or it did not follow the settings.
type ConfigFile struct {
	Repo   string `json:"repo"`
	Folder string `json:"folder"` // the one of the repository, or a worktree
	Agent  string `json:"agent,omitempty"`
	Path   string `json:"path"`
	Gone   bool   `json:"gone,omitempty"`
	// Why MCPScope does not write it. When that is empty, `mcpscope render` writes the file again.
	Problem string `json:"problem,omitempty"`
	Repair  string `json:"repair,omitempty"` // the command that lets MCPScope write it, when there is one
	Effect  string `json:"effect,omitempty"` // what the command does besides that, and what it needs
	Copy    string `json:"copy,omitempty"`   // it is right for this other copy of MCPScope, and starts that one
}

// Info reads the identity and the current revision of a running daemon.
func (c *Client) Info(ctx context.Context) (*DaemonInfo, error) {
	var info DaemonInfo
	if err := c.doJSON(ctx, "GET", "/healthz", nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// WatchEvents reads one change stream from the daemon's Unix socket and calls emit
// for each event. It returns when the stream ends, when the daemon hangs or when ctx is
// cancelled, and the error says why; the caller decides on a retry. While emit runs, the
// daemon merges changes.
func WatchEvents(ctx context.Context, socket string, emit func(Event)) (err error) {
	stream, stop := context.WithCancel(ctx)
	defer stop()
	silence := time.AfterFunc(maxSilence, stop)
	defer silence.Stop()
	defer func() {
		// A cancelled read can also fail with the error of the closed connection.
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if stream.Err() != nil {
			err = fmt.Errorf("the service sent nothing for %s: %w", maxSilence, context.DeadlineExceeded)
		}
	}()
	resp, err := openStream(stream, socket, "/api/v1/events", 5*time.Second)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errors.New("the running service has no event stream, because it is older than this command")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("event stream returned HTTP %d", resp.StatusCode)
	}
	scan := bufio.NewScanner(resp.Body)
	scan.Buffer(make([]byte, 0, 4096), maxEventLine)
	for ; scan.Scan(); silence.Reset(maxSilence) {
		silence.Stop() // emit can take long, and that is not the fault of the daemon
		data, ok := bytes.CutPrefix(scan.Bytes(), []byte("data:"))
		if !ok {
			continue // a comment, or the blank line after an event
		}
		var ev Event
		if err := json.Unmarshal(data, &ev); err != nil {
			return fmt.Errorf("decode event: %w", err)
		}
		emit(ev)
	}
	if err := scan.Err(); err != nil {
		return fmt.Errorf("read event stream: %w", err)
	}
	return fmt.Errorf("event stream ended: %w", io.EOF)
}

// openStream starts one server-sent event stream over the daemon's Unix socket. The
// connection belongs to this stream and closes with the response body, so a caller that
// reconnects for days leaves nothing behind.
func openStream(ctx context.Context, socket, path string, headerTimeout time.Duration) (*http.Response, error) {
	transport := &http.Transport{
		DisableKeepAlives:     true,
		ResponseHeaderTimeout: headerTimeout,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialSocket(ctx, socket, time.Second)
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost"+path, nil)
	if err != nil {
		return nil, err
	}
	return transport.RoundTrip(req)
}
