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
// and for its own check.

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

// allTools reads the tool list of a server to its end. All pages together have the time of one
// request, because an agent waits for all of them. With an error it also returns the tools that came
// before it. Its list is nil only when no answer had one.
func (d *Daemon) allTools(ctx context.Context, u upstream, bypass bool) ([]gatewayTool, error) {
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(d.proxy.listLimit, requestLimit))
	defer cancel()
	epoch := d.cache.Epoch(u.key.server)
	tools, pages, err := d.readTools(ctx, u, bypass)
	if pages > 1 && ctx.Err() == nil && d.cache.Epoch(u.key.server) != epoch {
		// The list changed in between, so its pages do not belong together. Begin once more.
		tools, _, err = d.readTools(ctx, u, bypass)
	}
	return tools, err
}

func (d *Daemon) readTools(ctx context.Context, u upstream, bypass bool) (tools []gatewayTool, pages int, err error) {
	known, asked := map[string]bool{}, map[string]bool{"": true}
	params := json.RawMessage("{}")
	for pages < maxToolPages {
		pages++
		raw, _, err := d.callUpstreamToolsList(ctx, u, rpcRequest{Method: "tools/list", Params: params}, bypass)
		if err != nil {
			return tools, pages, err
		}
		var page struct {
			Tools      []gatewayTool
			NextCursor json.RawMessage
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return tools, pages, err
		}
		if tools == nil && page.Tools != nil {
			tools = []gatewayTool{}
		}
		for _, tool := range page.Tools {
			if !known[tool.Name] {
				known[tool.Name] = true
				tools = append(tools, tool)
			}
		}
		cursor := cursorOf(page.NextCursor)
		if asked[cursor] { // the end, or a server that goes round in circles
			return tools, pages, nil
		}
		asked[cursor] = true
		params, _ = json.Marshal(map[string]json.RawMessage{"cursor": page.NextCursor})
	}
	return tools, pages, &refused{words: failure.Words{Cause: fmt.Sprintf("%s has more than %d pages of tools, so some are missing", d.describe(u.key.server).Name, maxToolPages)}}
}

// toolPage is a part of a tool list. Each tool says whether it only reads.
type toolPage struct {
	tools map[string]bool
	next  string // the cursor of the page behind it, or empty at the end
}

func readToolPage(raw []byte) (toolPage, error) {
	var doc struct {
		Tools []struct {
			Name        string
			Annotations struct{ ReadOnlyHint, DestructiveHint bool }
		}
		NextCursor json.RawMessage
	}
	err := json.Unmarshal(raw, &doc)
	page := toolPage{tools: map[string]bool{}, next: cursorOf(doc.NextCursor)}
	for _, tool := range doc.Tools {
		page.tools[tool.Name] = tool.Annotations.ReadOnlyHint && !tool.Annotations.DestructiveHint
	}
	return page, err
}

// toolList adds up the pages of the newest list of a server.
type toolList struct {
	toolPage
	whole bool // the status has the numbers of a list that somebody read to its end
}

// add puts page behind the ones before it. It reports whether the status gets these numbers: a new
// list that is only half read must not hide the tools of the last whole one.
func (l *toolList) add(cursor string, page toolPage) bool {
	switch cursor {
	case "":
		l.toolPage = page
	case l.next:
		maps.Copy(l.tools, page.tools)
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

// listChanged forgets the pages of a list that is no longer the one of the server. So the rest of it
// does not count.
func (p *proxyMemory) listChanged(st *serverState) {
	if list := p.lists[st]; list != nil {
		list.toolPage = toolPage{}
	}
}

// learnTools brings the answer to a list request of a server into the status.
func (d *Daemon) learnTools(u upstream, cursor string, raw []byte, err error) {
	if err != nil {
		// Without a first page agents get no tools now, whatever the server had before. A request
		// that was cancelled says nothing.
		if cursor == "" && !errors.Is(err, context.Canceled) {
			d.changeServer(u.key.server, u.st, func() {
				u.st.toolCount, u.st.readOnlyTools = 0, map[string]bool{}
				delete(d.proxy.lists, u.st)
			})
		}
		return
	}
	page, err := readToolPage(raw)
	if err != nil {
		return
	}
	d.changeServer(u.key.server, u.st, func() {
		list := d.proxy.lists[u.st]
		if list == nil {
			list = &toolList{}
			d.proxy.lists = remember(d.proxy.lists, u.st, list)
		}
		readOnly := map[string]bool{}
		if list.add(cursor, page) {
			u.st.toolCount = len(list.tools)
			for name, only := range list.tools {
				if only {
					readOnly[name] = true
				}
			}
		} else {
			// A tool of this page that writes now counts at once: nobody may keep its answers.
			for name := range u.st.readOnlyTools {
				if only, listed := page.tools[name]; only || !listed {
					readOnly[name] = true
				}
			}
		}
		u.st.readOnlyTools = readOnly
	})
}
