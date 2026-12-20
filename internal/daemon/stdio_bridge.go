package daemon

import (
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
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/scanner"
	"github.com/brandonwie/mcpscope/internal/stdio"
)

type stdioGrant = broker.StdioGrant

// Streams use catalog names, whereas the shared policy and kill switches
// use broker IDs. Never drop an intervening OFF event on a slow stream.
func (d *Daemon) publishStdioLocked() {
	next := make(map[scope]stdioGrant)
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
	clean := filepath.Clean(headerVal)
	if clean == real || clean == root {
		return real, nil
	}
	if filepath.IsAbs(clean) {
		if wt, e := filepath.EvalSymlinks(clean); e == nil && wt == clean && slices.Contains(scanner.LinkedWorktrees(real), wt) {
			return wt, nil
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
// the request that created it.
func (d *Daemon) attachStdio(u *upstream, header string) (func(), error) {
	if u.srv.Transport != "stdio" || !u.srv.AllowDaemonStdio || !u.g.enabled || (u.g.exposure != "gateway" && !u.srv.UsesDaemonStdio()) {
		return nil, errors.New("daemon stdio execution not approved")
	}
	wt, err := d.resolveWorktree(u.key.repo, header)
	if err != nil {
		return nil, err
	}
	command, args, env := u.srv.ExpandStdio()
	// encoding/json orders map keys deterministically.
	config, _ := json.Marshal([]any{command, args, env, u.g.policyGen})
	key := stdioBridgeKey{u.key.repo, wt, u.key.server, sha256.Sum256(config)}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.root.Err() != nil || d.kills[u.key.server] || u.g.ctx.Err() != nil || d.grants[u.key].policyGen != u.g.policyGen {
		return nil, context.Canceled
	}
	b := d.bridges[key]
	if b != nil {
		select {
		case <-b.client.Done():
			b = nil
		default:
		}
	}
	if b == nil {
		cmd := exec.Command(command, args...)
		cmd.Dir = wt
		cmd.Env = []string{"PWD=" + wt}
		for _, k := range []string{"HOME", "USER", "PATH", "LANG", "LC_ALL", "TMPDIR", "SHELL"} {
			if val, ok := os.LookupEnv(k); ok {
				cmd.Env = append(cmd.Env, k+"="+val)
			}
		}
		for k, v := range env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		cmd.Stderr = stdioLog{d, key.server}
		ctx, cancel := context.WithCancel(u.g.ctx)
		d.generation++
		st := &serverState{ctx: ctx, cancel: cancel, accountGen: d.generation, readOnlyTools: map[string]bool{}}
		init, _ := json.Marshal(map[string]any{"protocolVersion": "2025-11-25", "capabilities": struct{}{}, "clientInfo": map[string]string{"name": "mcpscope", "version": DaemonVersion}})
		scopeKey := u.key
		client, err := stdio.Start(ctx, cmd, init, func(msg stdio.Message) {
			if msg.Method == "notifications/tools/list_changed" {
				st.mu.Lock()
				st.readOnlyTools = map[string]bool{}
				st.mu.Unlock()
				d.cache.InvalidateServer(key.server)
				d.hub.broadcast(scopeKey)
				d.hub.broadcast(scope{key.repo, gatewayScopeID})
			}
		})
		if err != nil {
			cancel()
			return nil, err
		}
		b = &stdioBridge{client: client, state: st}
		d.bridges[key] = b
		d.bridgeWG.Add(1)
		go func() {
			defer d.bridgeWG.Done()
			<-client.Done()
			cancel()
			d.mu.Lock()
			if b.idle != nil {
				b.idle.Stop()
			}
			if d.bridges[key] == b {
				delete(d.bridges, key)
			}
			d.mu.Unlock()
		}()
	}
	if b.idle != nil {
		b.idle.Stop()
		b.idle = nil
	}
	b.active++
	u.st = b.state
	u.child = b.client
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
					delete(d.bridges, key)
					b.state.cancel()
				}
			})
			b.idle = timer
		}
	}, nil
}

const stdioLogLimit = 256 << 10

type stdioLog struct {
	d      *Daemon
	server string
}

// Server IDs are restricted to safe filename components by the manifest.
// Serialize appends across worktrees and keep draining after the cap.
func (l stdioLog) Write(p []byte) (int, error) {
	l.d.logMu.Lock()
	defer l.d.logMu.Unlock()
	dir := manifest.LogsDir(l.d.opts.StateDir)
	if os.MkdirAll(dir, 0700) != nil {
		return len(p), nil
	}
	f, err := os.OpenFile(filepath.Join(dir, "stdio-"+l.server+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return len(p), nil
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Mode().IsRegular() && f.Chmod(0600) == nil {
		left := stdioLogLimit - info.Size()
		if left < 0 {
			_ = f.Truncate(stdioLogLimit)
		}
		if left > 0 {
			_, _ = f.Write(p[:min(int64(len(p)), left)])
		}
	}
	return len(p), nil
}

func (d *Daemon) validWorktreeHeader(w http.ResponseWriter, r *http.Request, slug string) bool {
	values := r.Header.Values(worktreeHeader)
	if len(values) == 0 {
		return true
	}
	if _, err := d.resolveWorktree(slug, values[0]); err != nil || len(values) != 1 {
		http.Error(w, "invalid X-MCPScope-Worktree", http.StatusBadRequest)
		return false
	}
	return true
}
