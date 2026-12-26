package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/brandonwie/mcpscope/internal/failure"
)

// This file reads the tool lists of the servers. A list can come in pages: each one names the cursor
// of the next. An agent reads on by itself, and the service does it for the agents behind the gateway
// and for its own check. A list that the service reads is one request: a good first page does not show
// that the server works while a later one fails.

const (
	// requestLimit is how long a request may take that does not call a tool.
	requestLimit = 60 * time.Second
	// maxToolPages is far more than a server needs. It ends a list that has no end.
	maxToolPages = 100
)

// cursorOf returns a cursor in a form that can be compared. It is empty for the first page and behind
// the last one, because some servers write null or an empty text there.
func cursorOf(raw json.RawMessage) string {
	if text := string(canonicalJSON(raw)); text != "{}" && text != `""` {
		return text
	}
	return ""
}

// reading is what the service learned when it read a tool list.
type reading struct {
	names  map[string]bool
	raw    map[string]json.RawMessage // each tool as it came, by name
	pages  int
	fresh  bool  // some of it is from the server, and not all from the cache
	whole  bool  // the service read as far as it can
	failed bool  // the server did not answer
	err    error // why tools are missing
}

// allTools reads the tool list of a server to its end. All pages together have the time of one
// request, because an agent waits for all of them. With an error it also returns the tools that came
// before it. Its list is nil only when no answer had one.
func (d *Daemon) allTools(ctx context.Context, u upstream, bypass bool) ([]gatewayTool, error) {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(d.proxy.listLimit, requestLimit))
	defer cancel()
	u.listing = true
	epoch := d.cache.Epoch(u.key.server)
	tools, list := d.readTools(ctx, u, bypass)
	if list.pages > 1 && ctx.Err() == nil && d.cache.Epoch(u.key.server) != epoch {
		// The list changed in between, so its pages do not belong together. Begin once more.
		tools, list = d.readTools(ctx, u, bypass)
	}
	if list.fresh { // the cache says nothing about the server of now
		d.learnList(u, list)
	}
	return tools, list.err
}

func (d *Daemon) readTools(ctx context.Context, u upstream, bypass bool) (tools []gatewayTool, list reading) {
	list.names, list.raw = map[string]bool{}, map[string]json.RawMessage{}
	asked := map[string]bool{"": true}
	params := json.RawMessage("{}")
	for list.pages < maxToolPages {
		list.pages++
		raw, status, err := d.readPage(ctx, u, params, bypass)
		list.fresh = list.fresh || status != "HIT"
		if err != nil {
			var refusal *upstreamRPCError
			list.failed, list.err = list.pages > 1 || !errors.As(err, &refusal) || !refusal.aboutTheRequest(), err
			return tools, list
		}
		var page struct {
			Tools      []json.RawMessage
			NextCursor json.RawMessage
		}
		if list.err = json.Unmarshal(raw, &page); list.err != nil {
			return tools, list
		}
		if tools == nil && page.Tools != nil {
			tools = []gatewayTool{}
		}
		for _, text := range page.Tools {
			var tool gatewayTool
			if list.err = json.Unmarshal(text, &tool); list.err != nil {
				return tools, list
			}
			if !list.names[tool.Name] {
				list.names[tool.Name], list.raw[tool.Name] = true, text
				tools = append(tools, tool)
			}
		}
		cursor := cursorOf(page.NextCursor)
		if asked[cursor] { // the end, or a server that goes round in circles
			list.whole = true
			return tools, list
		}
		asked[cursor] = true
		params, _ = json.Marshal(map[string]json.RawMessage{"cursor": page.NextCursor})
	}
	list.whole = true
	list.err = &refused{words: failure.Words{Cause: fmt.Sprintf("%s has more than %d pages of tools, so some are missing", d.describe(u.key.server).Name, maxToolPages)}}
	return tools, list
}

// readPage asks for one page. Nobody waits for a check, so each of its pages has the time of one answer.
// A long list is then no server that does not answer.
func (d *Daemon) readPage(ctx context.Context, u upstream, params json.RawMessage, bypass bool) (json.RawMessage, string, error) {
	if u.check {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.checkTime())
		defer cancel()
	}
	return d.callUpstreamToolsList(ctx, u, rpcRequest{Method: "tools/list", Params: params}, bypass)
}

// toolPage is a part of a tool list. Each tool says whether it only reads.
type toolPage struct {
	tools map[string]bool
	raw   map[string]json.RawMessage // each tool as it came
	next  string                     // the cursor of the page behind it, or empty at the end
}

const incompleteList = "incomplete tool list: "

var errBadToolPage = errors.New(incompleteList + "malformed page of tools")

func readToolPage(raw []byte) (toolPage, error) {
	var doc struct {
		Tools      []json.RawMessage
		NextCursor json.RawMessage
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Tools == nil {
		return toolPage{}, errBadToolPage
	}
	page := toolPage{tools: map[string]bool{}, raw: map[string]json.RawMessage{}, next: cursorOf(doc.NextCursor)}
	for _, text := range doc.Tools {
		var tool gatewayTool
		if json.Unmarshal(text, &tool) != nil || tool.Name == "" {
			return toolPage{}, errBadToolPage
		}
		page.tools[tool.Name] = tool.Annotations.ReadOnlyHint && !tool.Annotations.DestructiveHint
		page.raw[tool.Name] = text
	}
	return page, nil
}

// toolList adds up the pages of the newest list that agents read from a server.
type toolList struct {
	toolPage
	whole bool            // the status has the numbers of a list that somebody read to its end
	reads map[string]bool // whether a tool only reads, from the newest page with that tool
	sure  map[string]bool // the tools that only read, as the server said since its last change, see trust
	// account is the one that the server said it to. For another one, a tool with the same name can write.
	account int64
}

// listOf needs Daemon.mu.
func (p *proxyMemory) listOf(st *serverState) *toolList {
	if p.lists[st] == nil {
		p.lists = remember(p.lists, st, &toolList{reads: map[string]bool{}, sure: map[string]bool{}})
	}
	return p.lists[st]
}

// add puts page behind the ones before it. It reports whether the status gets these numbers: a new
// list that is only half read must not hide the tools of the last whole one.
func (l *toolList) add(cursor string, page toolPage) bool {
	switch cursor {
	case "":
		l.toolPage = page
	case l.next:
		maps.Copy(l.tools, page.tools)
		maps.Copy(l.raw, page.raw)
		l.next = page.next
	default: // somebody reads on in an older list
		return false
	}
	if l.next == "" {
		l.whole = true
		return true
	}
	return !l.whole
}

// show gives the status the tools of a list. An older page of it does not hide that a tool writes now.
func (l *toolList) show(st *serverState, tools map[string]bool) {
	st.toolCount, st.readOnlyTools = len(tools), map[string]bool{}
	for name := range tools {
		if l.reads[name] {
			st.readOnlyTools[name] = true
		}
	}
	if l.whole {
		gone := func(name string, _ bool) bool { _, listed := tools[name]; return !listed }
		maps.DeleteFunc(l.reads, gone)
		maps.DeleteFunc(l.sure, gone)
	}
}

// showPages shows the pages so far. It returns the tools of all of them at the end of the list.
func (l *toolList) showPages(st *serverState) (whole map[string]json.RawMessage) {
	l.show(st, l.tools)
	if l.next == "" {
		whole, l.raw = l.raw, nil
	}
	return whole
}

// listChanged forgets the pages of a list that is no longer the one of the server. So the rest of it
// does not count. Each call of a tool goes to the server, until it says again that the tool only reads.
// The status keeps its numbers until somebody reads the new list.
func (p *proxyMemory) listChanged(st *serverState) {
	if list := p.lists[st]; list != nil {
		list.toolPage = toolPage{}
		clear(list.sure)
	}
}

// onlyReads tells whether a call of the tool may get an answer from the cache or share one with an equal call.
func (d *Daemon) onlyReads(u upstream, tool string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	list := d.proxy.lists[u.st]
	return list != nil && list.account == u.account && list.sure[tool]
}

// trust remembers which tools of a page only read. A page that somebody asked for before the tools changed can come after the
// news of that change. Nothing in it is sure any more, except that a tool writes.
func (d *Daemon) trust(u upstream, page toolPage) {
	d.mu.Lock()
	defer d.mu.Unlock()
	list, current := d.proxy.listOf(u.st), d.cache.Epoch(u.key.server) == *u.epoch
	if list.account != u.account {
		list.account = u.account
		clear(list.sure)
	}
	for name, reads := range page.tools {
		if !reads {
			delete(list.sure, name)
		} else if current {
			list.sure[name] = true
		}
	}
}

// learnTools brings the answer to a list request of a server into the status.
func (d *Daemon) learnTools(u upstream, cursor string, raw []byte, err error) error {
	var page toolPage
	var refusal *upstreamRPCError
	st := cmp.Or(u.local, u.st)
	if err == nil {
		if page, err = readToolPage(raw); err != nil {
			d.failed(u.key.server, st, err, nil)
		}
	} else if errors.As(err, &refusal) {
		// A bad cursor from an agent says nothing about the server. But if the server itself
		// just gave us that cursor, the list is incomplete even though some tools work.
		d.mu.RLock()
		list := d.proxy.lists[u.st]
		next := cursor != "" && (u.listing || list != nil && list.next == cursor)
		d.mu.RUnlock()
		if next {
			d.failed(u.key.server, st, fmt.Errorf(incompleteList+"%w", err), nil)
		} else if !refusal.aboutTheRequest() {
			d.failed(u.key.server, st, err, nil)
		}
	}
	if err != nil {
		// Without a first page agents get no tools now, whatever the server had before. A request
		// that was cancelled says nothing.
		if cursor == "" && !errors.Is(err, context.Canceled) {
			d.changeServer(u.key.server, u.st, func() {
				u.st.toolCount, u.st.readOnlyTools = 0, map[string]bool{}
				delete(d.proxy.lists, u.st)
			})
			d.proxy.retries.failed(u.key.server, 0) // a refusal matters only from now on, see mayTry
		}
		return err
	}
	var complete bool
	d.learn(u, func(list *toolList) map[string]json.RawMessage {
		maps.Copy(list.reads, page.tools)
		if !u.listing && list.add(cursor, page) { // else see learnList
			complete = page.next == ""
			return list.showPages(u.st)
		}
		// A tool of this page that writes now counts at once.
		maps.DeleteFunc(u.st.readOnlyTools, func(name string, _ bool) bool { return !list.reads[name] })
		return nil
	})
	if complete {
		d.works(u, "tools/list")
	}
	d.trust(u, page)
	if cursor == "" && page.next != "" && !u.listing && d.hub.waits(u.key.server) {
		d.readOn(u)
	}
	return nil
}

// learn runs fn, which brings a part of the newest list into the status. When that makes the list whole,
// fn returns all its tools, and agents get them from now on when the server does not answer.
func (d *Daemon) learn(u upstream, fn func(*toolList) (whole map[string]json.RawMessage)) {
	var list *wholeList
	d.changeServer(u.key.server, u.st, func() {
		if whole := fn(d.proxy.listOf(u.st)); whole != nil {
			list = d.proxy.keepWhole(u, whole)
		}
	})
	if list != nil {
		_, repo := u.home()
		d.hub.renew(scope{repo, u.key.server}, list)
	}
}

// learnCached brings a page that an agent got from the cache into the status. When the list changed
// while the agent read it, the agent begins again, and the last pages can be in the cache by then.
func (d *Daemon) learnCached(u upstream, cursor string, raw []byte) {
	page, err := readToolPage(raw)
	if err != nil || cursor == "" { // a first page of the cache is older than the list in the status
		return
	}
	d.learn(u, func(list *toolList) map[string]json.RawMessage {
		if list.add(cursor, page) {
			return list.showPages(u.st)
		}
		return nil
	})
}

// learnList brings a list that the service read itself into the status, all of it at once. So nothing
// that an agent asks meanwhile gets between its pages.
func (d *Daemon) learnList(u upstream, list reading) {
	d.learn(u, func(known *toolList) map[string]json.RawMessage {
		if list.whole || !known.whole && len(list.names) > 0 { // a part is more than nothing
			known.whole = list.whole
			known.show(u.st, list.names)
		}
		if list.whole {
			return list.raw
		}
		return nil
	})
	if !list.failed {
		d.works(u, "tools/list")
	}
}
