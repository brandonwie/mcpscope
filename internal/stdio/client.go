// Package stdio owns a single MCP child and its process group.
package stdio

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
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

type Client struct {
	cancel  context.CancelFunc
	done    chan struct{}
	ready   chan struct{}
	initErr error
	out     chan Message

	mu      sync.Mutex
	seq     uint64
	pending map[string]chan Message
}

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
	ctx, cancel := context.WithCancel(parent)
	c := &Client{cancel: cancel, done: make(chan struct{}), ready: make(chan struct{}), out: make(chan Message), pending: make(map[string]chan Message)}
	go func() {
		defer close(c.done)
		waited := make(chan struct{})
		go func() { _ = cmd.Wait(); close(waited); cancel() }()
		<-ctx.Done()
		terminateGroup(cmd.Process.Pid)
		<-waited
		stdout.Close()
	}()
	go func() {
		defer cancel()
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
		defer cancel()
		scan := bufio.NewScanner(stdout)
		scan.Buffer(make([]byte, 4096), 16<<20)
		for scan.Scan() {
			var msg Message
			if json.Unmarshal(scan.Bytes(), &msg) != nil {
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
				case ch <- msg:
				default:
				}
			}
		}
	}()
	go func() {
		defer close(c.ready)
		initCtx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		reply, err := c.call(initCtx, Message{Method: "initialize", Params: init})
		if err == nil && len(reply.Error) > 0 {
			err = errors.New("stdio initialize rejected")
		}
		if err == nil {
			err = c.Send(initCtx, Message{Method: "notifications/initialized"})
		}
		if err != nil {
			c.initErr = err
			cancel()
		}
	}()
	return c, nil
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
}

func (c *Client) Done() <-chan struct{} { return c.done }
func (c *Client) Close()                { c.cancel(); <-c.done }

func (c *Client) Send(ctx context.Context, msg Message) error {
	msg.JSONRPC = "2.0"
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return io.EOF
	case c.out <- msg:
		return nil
	}
}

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
	ch := make(chan Message, 1)
	original := msg.ID
	c.mu.Lock()
	c.seq++
	msg.ID, _ = json.Marshal(c.seq)
	id := string(msg.ID)
	c.pending[id] = ch
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }()
	if err := c.Send(ctx, msg); err != nil {
		return Message{}, err
	}
	select {
	case <-ctx.Done():
		return Message{}, ctx.Err()
	case <-c.done:
		return Message{}, io.EOF
	case reply := <-ch:
		reply.ID = original
		return reply, nil
	}
}
