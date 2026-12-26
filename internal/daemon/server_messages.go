package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// This file is about what a remote server says by itself: on the stream with the answer to a request, or on the one for news,
// which the service keeps open for all agents together. A part of it is only for one agent, and that is the same for a local
// server.

// mostAnswers is how many answers of the service to one stream are on their way at the same time. A server asks once in some
// seconds whether the service is still there, so only a flood gets no answer.
const mostAnswers = 8

// serverStream is a stream on which a server sends messages.
type serverStream struct {
	id             string
	srv            manifest.ServerConfig
	session, proto string
	keys           []string      // that the server got, see sentKeys
	answers        chan struct{} // see mostAnswers
}

func newServerStream(req *http.Request, id string, srv manifest.ServerConfig, session, proto string) serverStream {
	return serverStream{id, srv, session, proto, sentKeys(req, srv), make(chan struct{}, mostAnswers)}
}

// otherListChanged is for the lists that the service keeps beside the tools. No agent waits for this news, see initializeMCP. So it
// is enough that the next one gets a fresh list.
func otherListChanged(method string) bool {
	return method == "notifications/prompts/list_changed" || method == "notifications/resources/list_changed"
}

// hear takes a message that a server sent by itself.
func (d *Daemon) hear(ctx context.Context, from serverStream, msg rpcRequest) {
	switch {
	case msg.Method == "notifications/tools/list_changed":
		d.upstreamChanged(from.id)
	case otherListChanged(msg.Method):
		d.cache.InvalidateServer(from.id)
	case msg.Method == "notifications/progress":
		d.hearProgress(from.id, hide(msg.Params, from.keys))
	default:
		if len(msg.ID) > 0 && string(msg.ID) != "null" {
			d.answerServer(ctx, from, msg)
		}
	}
}

// answerServer answers a question of a server. Some end a session whose client does not answer a ping, and with it the calls
// of all chats. Every other question is about something that the service did not offer, see handshake. The server gets an
// error then, and does not wait for a person who never sees the question.
func (d *Daemon) answerServer(ctx context.Context, from serverStream, question rpcRequest) {
	answer := rpcResponse{JSONRPC: "2.0", ID: question.ID, Result: json.RawMessage("{}")}
	if question.Method != "ping" {
		answer.Result, answer.Error = nil, &rpcError{Code: -32601, Message: "method not found"}
	}
	select {
	case from.answers <- struct{}{}:
	default:
		return
	}
	go func() { // The stream goes on meanwhile, and its end does not take the answer back.
		defer func() { <-from.answers }()
		ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), d.checkTime())
		defer stop()
		_ = d.postUpstreamNotification(ctx, from.id, from.srv, from.session, from.proto, answer)
	}()
}

// progressOf names a request whose agent wants to hear of its progress: by the server, and by the token that the server got.
type progressOf struct{ server, token string }

// asker is the answer to a request whose agent wants to hear of its progress. With the first news it becomes a stream, and the
// answer itself is the last message there. So nobody else can get the news, and none comes after the answer.
type asker struct {
	http.ResponseWriter
	token json.RawMessage // of the agent

	mu           sync.Mutex
	stream, over bool
}

type askerKey struct{}

// withAsker prepares the answer to a request with these params. The context tells followProgress who asked. done is for the end of
// the request, because w is not valid after it.
func withAsker(ctx context.Context, w http.ResponseWriter, r *http.Request, params json.RawMessage) (_ context.Context, _ http.ResponseWriter, done func()) {
	_, meta := metaOf(params)
	if meta["progressToken"] == nil || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		return ctx, w, func() {}
	}
	a := &asker{ResponseWriter: w, token: meta["progressToken"]}
	return context.WithValue(ctx, askerKey{}, a), a, func() { a.end() }
}

// metaOf returns the params of a request and what they say about the request itself.
func metaOf(params json.RawMessage) (fields, meta map[string]json.RawMessage) {
	_ = json.Unmarshal(params, &fields)
	_ = json.Unmarshal(fields["_meta"], &meta)
	if string(meta["progressToken"]) == "null" {
		delete(meta, "progressToken")
	}
	return fields, meta
}

// followProgress gives a request another progress token when it has one. The agents of many chats count their requests alike, and
// the server gets them all in one session. Until done, the news with this token is for the agent that asked.
func (d *Daemon) followProgress(ctx context.Context, server string, params json.RawMessage) (_ json.RawMessage, done func()) {
	fields, meta := metaOf(params)
	if meta["progressToken"] == nil {
		return params, func() {}
	}
	token := strconv.FormatInt(d.rpcSeq.Add(1), 10)
	meta["progressToken"] = json.RawMessage(token)
	fields["_meta"], _ = json.Marshal(meta)
	params, _ = json.Marshal(fields)
	if a, ok := ctx.Value(askerKey{}).(*asker); ok {
		d.proxy.askers.Store(progressOf{server, token}, a)
	}
	return params, func() { d.proxy.askers.Delete(progressOf{server, token}) }
}

// hearProgress takes news about a request, and drops those for one that has its answer.
func (d *Daemon) hearProgress(server string, params json.RawMessage) {
	var news map[string]json.RawMessage
	_ = json.Unmarshal(params, &news)
	if a, waits := d.proxy.askers.Load(progressOf{server, string(news["progressToken"])}); waits {
		a.(*asker).tell(news)
	}
}

// tell sends news of the progress to the agent. An agent that takes nothing any more must not hold up the stream of the server
// for the others.
func (a *asker) tell(news map[string]json.RawMessage) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.over {
		return
	}
	news["progressToken"] = a.token
	params, _ := json.Marshal(news)
	text, _ := json.Marshal(rpcRequest{JSONRPC: "2.0", Method: "notifications/progress", Params: params})
	if !a.stream {
		a.stream = true
		a.ResponseWriter.Header().Set("Content-Type", "text/event-stream")
		a.ResponseWriter.Header().Set("Cache-Control", "no-cache")
	}
	rc := http.NewResponseController(a.ResponseWriter)
	_ = rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := fmt.Fprintf(a.ResponseWriter, "data: %s\n\n", text)
	if err == nil {
		err = rc.Flush()
	}
	_ = rc.SetWriteDeadline(time.Time{})
	a.over = err != nil
}

// end lets no more news go out. It reports whether the answer has to be an event of the stream.
func (a *asker) end() (stream bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.over = true
	return a.stream
}

// Whoever writes the answer begins with its header. From then on the writer is not for the news any more.
func (a *asker) Header() http.Header {
	a.end()
	return a.ResponseWriter.Header()
}

func (a *asker) WriteHeader(status int) {
	if !a.end() {
		a.ResponseWriter.WriteHeader(status)
	}
}

func (a *asker) Write(answer []byte) (int, error) {
	if a.end() {
		_, err := fmt.Fprintf(a.ResponseWriter, "data: %s\n", answer) // the answer ends with a new line of its own
		return len(answer), err
	}
	return a.ResponseWriter.Write(answer)
}
