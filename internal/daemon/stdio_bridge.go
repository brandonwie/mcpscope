package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

type stdioGrant = broker.StdioGrant

// Streams use catalog names, whereas the shared policy and kill switches
// use broker IDs. Never drop an intervening OFF event on a slow stream.
func (d *Daemon) publishStdioLocked() {
	next := make(map[scope]stdioGrant)
	for name, row := range d.manifest.Global.Servers {
		srv := d.manifest.Servers[name]
		if !row.Enabled || srv.EffectiveStdioMode() != "shim" {
			continue
		}
		id := srv.EffectiveBrokerID(name)
		if g, ok := d.grants[scope{manifest.GlobalScope, id}]; ok {
			next[scope{manifest.GlobalScope, name}] = stdioGrant{Enabled: g.enabled, Killed: d.kills[id], Exposure: g.exposure, Generation: g.policyGen, Mode: "shim"}
		}
	}
	for slug, repo := range d.manifest.Repos {
		for name := range repo.Servers {
			srv := d.manifest.Servers[name]
			if srv.Transport != "stdio" {
				continue
			}
			id := srv.EffectiveBrokerID(name)
			g, ok := d.grants[scope{slug, id}]
			if !ok {
				continue
			}
			next[scope{slug, name}] = stdioGrant{Enabled: g.enabled, Killed: d.kills[id], Exposure: g.exposure, Generation: g.policyGen, Mode: srv.EffectiveStdioMode()}
		}
	}
	for key, streams := range d.stdioStreams {
		grant, ok := next[key]
		if ok && grant == d.stdioGrants[key] {
			continue
		}
		for ch := range streams {
			if ok {
				select {
				case ch <- grant:
					continue
				default:
				}
			} else {
				removed := stdioGrant{Removed: true}
				select {
				case ch <- removed:
				default:
					select {
					case <-ch:
					default:
					}
					select {
					case ch <- removed:
					default:
					}
				}
			}
			close(ch)
			delete(streams, ch)
		}
	}
	d.stdioGrants = next
}

func (d *Daemon) handleStdioEvents(w http.ResponseWriter, r *http.Request) {
	d.maybeReloadManifest()
	q := r.URL.Query()
	key := scope{q.Get("repo"), q.Get("server")}
	ch := make(chan stdioGrant, 32)
	d.mu.Lock()
	first, ok := d.stdioGrants[key]
	if !ok {
		d.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if d.stdioStreams[key] == nil {
		d.stdioStreams[key] = map[chan stdioGrant]bool{}
	}
	d.stdioStreams[key][ch] = true
	ch <- first
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.stdioStreams[key], ch)
		if len(d.stdioStreams[key]) == 0 {
			delete(d.stdioStreams, key)
		}
		d.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	rc := http.NewResponseController(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-d.root.Done():
			return
		case g, ok := <-ch:
			if !ok {
				return
			}
			b, _ := json.Marshal(g)
			_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil || rc.Flush() != nil {
				return
			}
			_ = rc.SetWriteDeadline(time.Time{})
		}
	}
}

const worktreeHeader = "X-MCPScope-Worktree"

func (d *Daemon) resolveWorktree(slug, headerVal string) (string, error) {
	d.mu.RLock()
	repo, ok := d.manifest.Repos[slug]
	d.mu.RUnlock()
	if !ok {
		return "", errors.New("unknown repository")
	}
	root, err := manifest.ExpandHome(repo.Path)
	if err != nil {
		return "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	if headerVal == "" {
		return real, nil
	}
	for _, folder := range manifest.HeaderFolders(headerVal) {
		clean := filepath.Clean(folder)
		if clean == real || clean == root {
			return real, nil
		}
		if filepath.IsAbs(clean) {
			if wt, e := filepath.EvalSymlinks(clean); e == nil && wt == clean && slices.Contains(scanner.LinkedWorktrees(real), wt) {
				return wt, nil
			}
		}
	}
	return "", errors.New("invalid X-MCPScope-Worktree: expected the repository or a linked worktree")
}

type stdioBridgeKey struct {
	repo, worktree, server string
	configGen              [32]byte
}

type stdioBridge struct {
	client *stdio.Client
	state  *serverState
	idle   *time.Timer
	active int
}

// attachStdio assigns a private cache epoch and read-only index to each
// process. Revocation cancels the process even if an HTTP flight outlives
// the request that created it. Fork/exec happens outside d.mu so unrelated
// requests never stall while a child starts.
func (d *Daemon) attachStdio(u *upstream, header string) (func(), error) {
	if u.srv.Transport != "stdio" || !u.srv.AllowDaemonStdio || !u.g.enabled || (u.g.exposure != "gateway" && !u.srv.UsesDaemonStdio()) {
		return nil, errors.New("daemon stdio execution not approved")
	}
	wt, err := d.resolveWorktree(u.key.repo, header)
	if err != nil {
		return nil, err
	}
	u.local, u.worktree = u.st, wt
	command, args, env := u.srv.ExpandStdio()
	words, env, err := stdio.FillIn(append([]string{command}, args...), env, func(name string) (string, bool) {
		if name == "PATH" {
			return d.proxy.userPath.Get(d.root), true // see localCommand
		}
		return os.LookupEnv(name)
	})
	if err != nil {
		d.failed(u.key.server, u.local, err, nil)
		return nil, err
	}
	command, args = words[0], words[1:]
	// encoding/json orders map keys deterministically.
	config, _ := json.Marshal([]any{command, args, env, u.g.policyGen})
	key := stdioBridgeKey{u.key.repo, wt, u.key.server, sha256.Sum256(config)}

	for {
		d.mu.Lock()
		if d.root.Err() != nil || d.kills[u.key.server] || u.g.ctx.Err() != nil || d.grants[u.key].policyGen != u.g.policyGen {
			d.mu.Unlock()
			return nil, context.Canceled
		}
		if b := d.bridges[key]; b != nil {
			select {
			case <-b.client.Done():
				d.dropBridgeLocked(key)
			default:
				if b.idle != nil {
					b.idle.Stop()
					b.idle = nil
				}
				b.active++
				u.st = b.state
				u.child = b.client
				d.mu.Unlock()
				return d.stdioReleaseFunc(key, b), nil
			}
		}
		if waitCh := d.stdioStarting[key]; waitCh != nil {
			d.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-u.g.ctx.Done():
				return nil, context.Canceled
			case <-d.root.Done():
				return nil, context.Canceled
			}
		}
		waitCh := make(chan struct{})
		d.stdioStarting[key] = waitCh
		d.generation++
		gen := d.generation
		d.mu.Unlock()

		finishStart := func() {
			d.mu.Lock()
			if d.stdioStarting[key] == waitCh {
				delete(d.stdioStarting, key)
				close(waitCh)
			}
			d.mu.Unlock()
		}

		cmd := d.localCommand(command, args, env)
		cmd.Dir = wt
		cmd.Env = append(cmd.Env, "PWD="+wt)
		cmd.Stderr = d.stdioLogFor(key.server)
		ctx, cancel := context.WithCancel(u.g.ctx)
		st := &serverState{ctx: ctx, cancel: cancel, accountGen: gen, readOnlyTools: map[string]bool{}}
		scopeKey := u.key
		var clientPtr atomic.Pointer[stdio.Client]
		clientReady := make(chan struct{})
		client, err := stdio.Start(ctx, cmd, handshake, func(msg stdio.Message) {
			if msg.Method == "notifications/tools/list_changed" {
				d.cache.InvalidateServer(key.server) // before the rest, see trust
				d.changeServer(key.server, st, func() {
					st.readOnlyTools = map[string]bool{}
					d.proxy.listChanged(st)
				})
				d.hub.broadcast(scopeKey)
				d.hub.broadcast(scope{key.repo, gatewayScopeID})
				return
			}
			if otherListChanged(msg.Method) {
				d.cache.InvalidateServer(key.server)
				return
			}
			if msg.Method == "notifications/progress" {
				d.hearProgress(key.server, msg.Params)
				return
			}
			trimmedID := bytes.TrimSpace(msg.ID)
			if len(trimmedID) > 0 && !bytes.Equal(trimmedID, []byte("null")) {
				go func(m stdio.Message) {
					select {
					case <-clientReady:
					case <-ctx.Done():
						return
					}
					c := clientPtr.Load()
					if c == nil {
						return
					}
					resp := stdio.Message{ID: m.ID}
					if m.Method == "ping" {
						resp.Result = json.RawMessage("{}")
					} else {
						resp.Error = json.RawMessage(`{"code":-32601,"message":"method not found"}`)
					}
					_ = c.SendResponse(ctx, resp)
				}(msg)
			}
		})
		if err != nil {
			close(clientReady)
			cancel()
			finishStart()
			d.failed(u.key.server, u.local, err, nil)
			return nil, err
		}
		clientPtr.Store(client)
		close(clientReady)

		d.mu.Lock()
		revoked := d.root.Err() != nil || d.kills[u.key.server] || u.g.ctx.Err() != nil || d.grants[u.key].policyGen != u.g.policyGen
		if revoked {
			if d.stdioStarting[key] == waitCh {
				delete(d.stdioStarting, key)
				close(waitCh)
			}
			d.mu.Unlock()
			cancel()
			client.Close()
			return nil, context.Canceled
		}
		b := &stdioBridge{client: client, state: st, active: 1}
		d.bridges[key] = b
		if d.stdioStarting[key] == waitCh {
			delete(d.stdioStarting, key)
			close(waitCh)
		}
		d.bridgeWG.Add(1)
		u.st = b.state
		u.child = b.client
		d.mu.Unlock()

		server := u.local
		go func() {
			defer d.bridgeWG.Done()
			<-client.Done()
			cancel()
			startErr := client.StartError()
			d.mu.Lock()
			defer d.mu.Unlock()
			if b.idle != nil {
				b.idle.Stop()
			}
			if d.bridges[key] != b {
				return // the next process has its place, and that one can work
			}
			d.changeServerLocked(key.server, func() {
				delete(d.bridges, key)
				if startErr != nil && !errors.Is(startErr, context.Canceled) {
					// The agent can be gone by now, and then no request brings the error.
					server.mu.Lock()
					server.lastError = clip(failure.Clean(startErr.Error()))
					server.mu.Unlock()
				}
			})
		}()
		return d.stdioReleaseFunc(key, b), nil
	}
}

// localCommand prepares the command of a local server that the user has allowed. It finds the
// command where the user's shell finds it, unless the settings of the server name a PATH.
func (d *Daemon) localCommand(command string, args []string, env map[string]string) *exec.Cmd {
	path, ok := env["PATH"]
	if !ok {
		path = d.proxy.userPath.Get(d.root)
	}
	file, err := stdio.Find(command, path)
	cmd := &exec.Cmd{Path: file, Args: append([]string{command}, args...), Err: err}
	for _, k := range []string{"HOME", "USER", "LANG", "LC_ALL", "TMPDIR", "SHELL"} {
		if val, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+val)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+path)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	return cmd
}

// dropBridgeLocked forgets a child process. Status then no longer shows its tools.
func (d *Daemon) dropBridgeLocked(key stdioBridgeKey) {
	d.changeServerLocked(key.server, func() { delete(d.bridges, key) })
}

// leave ends the local servers in a worktree that Git removed or made anew, and forgets what they answered. They work
// in a folder that is gone, also when there is a new one with that name.
func (d *Daemon) leave(worktree string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for key, b := range d.bridges {
		if key.worktree == worktree {
			d.dropBridgeLocked(key)
			b.state.cancel()
		}
	}
	d.proxy.forget(func(at place) bool { return at.worktree == worktree })
}

func (d *Daemon) stdioReleaseFunc(key stdioBridgeKey, b *stdioBridge) func() {
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		b.active--
		if b.active == 0 && d.bridges[key] == b {
			var timer *time.Timer
			timer = time.AfterFunc(d.opts.StdioIdleTimeout, func() {
				d.mu.Lock()
				defer d.mu.Unlock()
				if b.idle == timer && d.bridges[key] == b {
					d.dropBridgeLocked(key)
					b.state.cancel()
				}
			})
			b.idle = timer
		}
	}
}

const stdioLogLimit = 256 << 10

type stdioLogWriter struct {
	mu       sync.Mutex
	file     string
	f        *os.File
	size     int64
	dirReady bool
}

func (d *Daemon) stdioLogFor(server string) *stdioLogWriter {
	d.logMu.Lock()
	defer d.logMu.Unlock()
	if w, ok := d.stdioLogs[server]; ok {
		return w
	}
	w := &stdioLogWriter{file: stdio.LogFile(d.opts.StateDir, server)}
	d.stdioLogs[server] = w
	return w
}

func (d *Daemon) closeStdioLogs() {
	d.logMu.Lock()
	defer d.logMu.Unlock()
	for _, w := range d.stdioLogs {
		w.close()
	}
	d.stdioLogs = make(map[string]*stdioLogWriter)
}

func (w *stdioLogWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
}

func (w *stdioLogWriter) openLocked(trunc bool) error {
	if !w.dirReady {
		if err := manifest.PrivateDir(filepath.Dir(w.file)); err != nil {
			return err
		}
		w.dirReady = true
	}
	flags := os.O_CREATE | os.O_WRONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if trunc {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_APPEND
	}
	f, err := os.OpenFile(w.file, flags, 0600)
	if err != nil {
		w.dirReady = false
		return err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || f.Chmod(0600) != nil {
		_ = f.Close()
		return errors.New("stdio log path is not a regular file")
	}
	w.f = f
	w.size = info.Size()
	return nil
}

// Server IDs are restricted to safe filename components by the manifest.
// Each server uses its own mutex and rotates once at 256 KiB (<= 512 KiB total).
func (w *stdioLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		if w.openLocked(false) != nil {
			return len(p), nil
		}
	}
	chunk := p
	if len(chunk) > stdioLogLimit {
		chunk = chunk[len(chunk)-stdioLogLimit:]
	}
	if w.size+int64(len(chunk)) > stdioLogLimit {
		_ = w.f.Close()
		w.f = nil
		_ = os.Rename(w.file, w.file+".1")
		if w.openLocked(true) != nil {
			return len(p), nil
		}
	}
	n, err := w.f.Write(chunk)
	if err != nil {
		_ = w.f.Close()
		w.f = nil
		return len(p), nil
	}
	w.size += int64(n)
	return len(p), nil
}

// worktreeOf returns the folder that a request is for. It refuses a request that names a wrong one.
func (d *Daemon) worktreeOf(w http.ResponseWriter, r *http.Request, slug string) (folder string, ok bool) {
	values := r.Header.Values(worktreeHeader)
	folder, err := d.resolveWorktree(slug, r.Header.Get(worktreeHeader))
	if len(values) > 1 || len(values) == 1 && err != nil {
		http.Error(w, "invalid X-MCPScope-Worktree", http.StatusBadRequest)
		return "", false
	}
	return folder, true
}
