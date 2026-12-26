// Package stdio owns a single MCP child and its process group.
package stdio

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"syscall"
	"time"
)

type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// Experimental goes into the capabilities of every "initialize" answer. Codex keeps the tool list of
// an address for half an hour, so without it a new chat in a running Codex still has the tools of a
// server that was turned off. The other agents ignore it.
var Experimental = map[string]any{"codex/tool-catalog-cache": map[string]bool{"cacheable": false}}

type callResult struct {
	msg Message
	err error
}

type Client struct {
	cancel  context.CancelCauseFunc
	done    chan struct{}
	endErr  error // why the process is gone, set before done closes
	ready   chan struct{}
	hello   json.RawMessage // the answer to "initialize"
	initErr error
	out     chan Message

	mu      sync.Mutex
	seq     uint64
	pending map[string]chan callResult
}

const (
	maxLine     = 16 << 20
	oversizeCap = 4096 // bytes kept from start and end of an oversized line to locate "id"
)

var (
	// ErrTooLarge reports that a server sent one answer larger than MCPScope reads.
	ErrTooLarge = fmt.Errorf("the answer is larger than %d MB", maxLine>>20)
	// errClosedOutput ends a command that still runs but can no longer answer.
	errClosedOutput = errors.New("the command closed its output")
	errNoAnswer     = errors.New("the command did not answer in time")
)

// startLimit is how long a command may take to answer its first message. The tests change it.
var startLimit = 30 * time.Second

// Start initializes once in the background. All concurrent calls wait for the
// same handshake. The owner's context controls the whole process lifetime.
func Start(parent context.Context, cmd *exec.Cmd, init json.RawMessage, notify func(Message)) (*Client, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// Own the read end so Wait can detect an exited leader even when a
	// grandchild still has the write end open.
	stdout, writer, err := os.Pipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	cmd.Stdout = writer
	defer writer.Close()
	cmd.WaitDelay = 100 * time.Millisecond
	if err = cmd.Start(); err != nil {
		in.Close()
		stdout.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(parent)
	c := &Client{
		cancel:  cancel,
		done:    make(chan struct{}),
		ready:   make(chan struct{}),
		out:     make(chan Message),
		pending: make(map[string]chan callResult),
	}
	go func() {
		defer close(c.done)
		waited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(waited); cancel(nil) }()
		select {
		case <-waited:
		case <-ctx.Done():
			// A process that exits closes its output first. Give it the moment to do so, because
			// its exit status says more.
			if errors.Is(context.Cause(ctx), errClosedOutput) {
				select {
				case <-waited:
				case <-time.After(100 * time.Millisecond):
				}
			}
		}
		select {
		case <-waited:
			// Leader already exited and was reaped. Only signal the process group
			// if surviving grandchildren still hold pgid == pid (preventing reuse).
			if syscall.Kill(-cmd.Process.Pid, 0) == nil {
				terminateGroup(cmd.Process.Pid)
			}
			c.endErr = c.exited(cmd.ProcessState)
		default:
			terminateGroup(cmd.Process.Pid)
			<-waited
			c.endErr = context.Cause(ctx)
		}
		stdout.Close()
	}()
	go func() {
		defer cancel(errClosedOutput)
		defer in.Close()
		enc := json.NewEncoder(in)
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-c.out:
				if enc.Encode(msg) != nil {
					return
				}
			}
		}
	}()
	go func() {
		defer cancel(errClosedOutput)
		reader := bufio.NewReaderSize(stdout, 64<<10)
		for {
			line, tail, err := readLine(reader, maxLine)
			if errors.Is(err, ErrTooLarge) {
				// Keep the process alive and fail only the call whose answer passed the limit.
				if id := extractResponseID(line, tail); id != "" {
					c.mu.Lock()
					ch := c.pending[id]
					c.mu.Unlock()
					if ch != nil {
						select {
						case ch <- callResult{err: ErrTooLarge}:
						default:
						}
					}
				}
				continue
			}
			if err != nil {
				return
			}
			var msg Message
			if json.Unmarshal(line, &msg) != nil {
				continue
			}
			if msg.Method != "" {
				if notify != nil {
					notify(msg)
				}
				continue
			}
			c.mu.Lock()
			ch := c.pending[string(msg.ID)]
			c.mu.Unlock()
			if ch != nil {
				select {
				case ch <- callResult{msg: msg}:
				default:
				}
			}
		}
	}()
	go func() {
		defer close(c.ready)
		// Not a child of ctx or parent, which both end with the process: c.done brings the reason.
		initCtx, stop := context.WithTimeout(context.Background(), startLimit)
		defer stop()
		reply, err := c.call(initCtx, Message{Method: "initialize", Params: init})
		if err == nil && len(reply.Error) > 0 {
			err = fmt.Errorf("the command refused to start a session: %s", refusal(reply.Error))
		}
		if err == nil {
			err = c.sendRaw(initCtx, Message{Method: "notifications/initialized"})
		}
		if errors.Is(err, context.DeadlineExceeded) {
			err = errNoAnswer
		}
		if err != nil {
			c.initErr = err
			cancel(nil)
			return
		}
		c.hello = reply.Result
	}()
	return c, nil
}

// refusal returns the message of a JSON-RPC error.
func refusal(raw json.RawMessage) string {
	var e struct{ Message string }
	if json.Unmarshal(raw, &e) != nil || e.Message == "" {
		return "no reason"
	}
	return e.Message
}

// exited says how a command ended by itself. A command that never answered the handshake could
// not run at all, which is another problem than one that stops in the middle of its work.
func (c *Client) exited(state *os.ProcessState) error {
	select {
	case <-c.ready:
		return fmt.Errorf("the command ended (%s)", state)
	default:
		return fmt.Errorf("the command ended at once (%s)", state)
	}
}

func terminateGroup(pid int) {
	if syscall.Kill(-pid, syscall.SIGTERM) == syscall.ESRCH {
		return
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if syscall.Kill(-pid, 0) == syscall.ESRCH {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	killDeadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(killDeadline) {
		if syscall.Kill(-pid, 0) == syscall.ESRCH {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) Close()                { c.cancel(nil); <-c.done }

// Hello returns the answer of the command to "initialize", or nothing when it does not come within limit.
func (c *Client) Hello(limit time.Duration) json.RawMessage {
	select {
	case <-c.ready:
		return c.hello
	case <-time.After(limit):
		return nil
	}
}

// Started reports whether the command answered to "initialize", so that it gets the requests.
func (c *Client) Started() bool {
	select {
	case <-c.ready:
		return c.initErr == nil
	default:
		return false
	}
}

// StartError waits for the first answer of the command. It says why there was none, also when no
// request waited for it.
func (c *Client) StartError() error {
	<-c.ready
	return c.initErr
}

func (c *Client) sendRaw(ctx context.Context, msg Message) error {
	msg.JSONRPC = "2.0"
	if err := ctx.Err(); err != nil { // else the select below can still send it
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.endErr
	case c.out <- msg:
		return nil
	}
}

// SendResponse delivers a JSON-RPC response to a server-to-client request
// without waiting for handshake completion.
func (c *Client) SendResponse(ctx context.Context, msg Message) error {
	return c.sendRaw(ctx, msg)
}

// Send delivers a client notification after the child's initialize handshake succeeds.
func (c *Client) Send(ctx context.Context, msg Message) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ready:
		if c.initErr != nil {
			return c.initErr
		}
	}
	return c.sendRaw(ctx, msg)
}

// passOn tells the command that the agent cancelled request id. The command need not go on with it then, and nobody
// waits for its answer.
func (c *Client) passOn(why map[string]json.RawMessage, id json.RawMessage) {
	params := maps.Clone(why)
	params["requestId"] = id // the agent knows another one
	raw, _ := json.Marshal(params)
	ctx, stop := context.WithTimeout(context.Background(), startLimit) // for a command that reads nothing any more
	defer stop()
	_ = c.sendRaw(ctx, Message{Method: "notifications/cancelled", Params: raw})
}

// Call sends a request and waits for its answer. A request whose context ends before the command got it is never sent.
func (c *Client) Call(ctx context.Context, msg Message) (Message, error) {
	select {
	case <-ctx.Done():
		return Message{}, ctx.Err()
	case <-c.ready:
		if c.initErr != nil {
			return Message{}, c.initErr
		}
	}
	return c.call(ctx, msg)
}

func (c *Client) call(ctx context.Context, msg Message) (Message, error) {
	ch := make(chan callResult, 1)
	original := msg.ID
	c.mu.Lock()
	c.seq++
	msg.ID, _ = json.Marshal(c.seq)
	id := string(msg.ID)
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()
	if err := c.sendRaw(ctx, msg); err != nil {
		return Message{}, err
	}
	select {
	case <-ctx.Done():
		if why := Cancelled(ctx); why != nil {
			c.passOn(why, msg.ID)
		}
		return Message{}, ctx.Err()
	case <-c.done:
		return Message{}, c.endErr
	case res := <-ch:
		if res.err != nil {
			return Message{}, res.err
		}
		// An ID alone does not say that the command finished the request.
		if len(res.msg.Result) == 0 && len(res.msg.Error) == 0 {
			return Message{}, errors.New("missing JSON-RPC result from the command")
		}
		res.msg.ID = original
		return res.msg, nil
	}
}

// readLine reads one newline-delimited line up to limit bytes (excluding trailing \r\n).
// When a line exceeds limit, it drains the remainder up to the next newline or EOF and returns
// its first and last oversizeCap bytes alongside ErrTooLarge so the reader stays synchronized.
func readLine(r *bufio.Reader, limit int) (head, tail []byte, err error) {
	var buf []byte
	tooLarge := false
	keepTail := func(chunk []byte) {
		if len(chunk) >= oversizeCap {
			tail = append(tail[:0], chunk[len(chunk)-oversizeCap:]...)
			return
		}
		if over := len(tail) + len(chunk) - oversizeCap; over > 0 {
			tail = append(tail[:0], tail[over:]...)
		}
		tail = append(tail, chunk...)
	}
	for {
		frag, rerr := r.ReadSlice('\n')
		if rerr == bufio.ErrBufferFull {
			if !tooLarge {
				if len(buf)+len(frag) > limit+1 { // +1 in case the final byte before \n is \r
					if len(buf) < oversizeCap {
						buf = append(buf, frag[:min(len(frag), oversizeCap-len(buf))]...)
					}
					// Copy head into a small slice so the multi-MB buffer can be collected while draining.
					head = append([]byte(nil), buf[:min(len(buf), oversizeCap)]...)
					buf = nil
					keepTail(frag)
					tooLarge = true
				} else {
					buf = append(buf, frag...)
				}
			} else {
				keepTail(frag)
			}
			continue
		}
		trimmed := bytes.TrimSuffix(frag, []byte("\n"))
		if tooLarge {
			keepTail(trimmed)
			if rerr != nil && rerr != io.EOF {
				return head, tail, rerr
			}
			return head, tail, ErrTooLarge
		}
		buf = append(buf, trimmed...)
		buf = bytes.TrimSuffix(buf, []byte("\r"))
		if len(buf) > limit {
			head = append([]byte(nil), buf[:min(len(buf), oversizeCap)]...)
			tail = append([]byte(nil), buf[max(0, len(buf)-oversizeCap):]...)
			if rerr != nil && rerr != io.EOF {
				return head, tail, rerr
			}
			return head, tail, ErrTooLarge
		}
		if rerr != nil {
			if rerr == io.EOF && len(buf) > 0 {
				return buf, nil, nil
			}
			return nil, nil, rerr
		}
		return buf, nil, nil
	}
}

var tailIDPattern = regexp.MustCompile(`(?:}|\]|"|true|false|null|\d)\s*,\s*"id"\s*:\s*(\d+|"(?:[^"\\]|\\.)*")\s*(?:,|\})`)

// extractResponseID finds the top-level JSON-RPC "id" from the head (or tail) of an oversized line.
func extractResponseID(head, tail []byte) string {
	dec := json.NewDecoder(bytes.NewReader(head))
	dec.UseNumber()
	tok, err := dec.Token()
	if err == nil && tok == json.Delim('{') {
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				break
			}
			key, ok := keyTok.(string)
			if !ok {
				break
			}
			if key == "id" {
				var raw json.RawMessage
				if dec.Decode(&raw) == nil {
					return string(bytes.TrimSpace(raw))
				}
				break
			}
			if !skipJSONValue(dec) {
				break
			}
		}
	}
	if m := tailIDPattern.FindAllSubmatch(tail, -1); len(m) > 0 {
		return string(m[len(m)-1][1])
	}
	return ""
}

func skipJSONValue(dec *json.Decoder) bool {
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	delim, ok := tok.(json.Delim)
	if !ok || (delim != '{' && delim != '[') {
		return true
	}
	for depth := 1; depth > 0; {
		t, err := dec.Token()
		if err != nil {
			return false
		}
		if d, ok := t.(json.Delim); ok {
			switch d {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
	}
	return true
}
