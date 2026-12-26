package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/brandonwie/mcpscope/internal/manifest"
)

// crowdServer is what a server does for many chats that share one session. Each call says in its arguments who made it.
type crowdServer struct {
	*wireServer
	mu      sync.Mutex
	alive   string                   // the session that the server knows
	refused map[string]bool          // the calls that wait for the next session
	reached map[string]int           // how often a call came
	hanging map[string]chan struct{} // by the number of the call at the server
	ended   map[string]bool          // the calls that a cancel ended
}

func (s *crowdServer) serve(w http.ResponseWriter, msg message) bool {
	var params struct {
		Arguments struct{ Who, How string }
		RequestID json.RawMessage
	}
	_ = json.Unmarshal(msg.Params, &params)
	who := params.Arguments.Who
	_, meta := metaOf(msg.Params)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch msg.Method {
	case "notifications/initialized":
		s.alive = msg.session
	case "notifications/cancelled":
		if call := s.hanging[string(params.RequestID)]; call != nil {
			close(call)
			delete(s.hanging, string(params.RequestID))
		}
	case "tools/call":
		if len(s.reached)%50 == 49 && len(s.refused) == 0 {
			s.alive = "" // a call that already waits for a new session must find that one
		}
		if msg.session != s.alive {
			s.refused[who] = true
			w.WriteHeader(map[bool]int{true: http.StatusBadRequest, false: http.StatusNotFound}[msg.session == ""])
			return true
		}
		delete(s.refused, who)
		s.reached[who]++
		news := func(progress int) string {
			return fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":%s,"progress":%d,"message":%q}}`, meta["progressToken"], progress, who)
		}
		switch params.Arguments.How {
		case "refused":
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"Invalid arguments","data":%q}}`, msg.ID, who)
		case "hangs":
			call := make(chan struct{})
			s.hanging[string(msg.ID)] = call
			w.Header().Set("Content-Type", "text/event-stream")
			_ = http.NewResponseController(w).Flush()
			s.mu.Unlock()
			<-call
			s.mu.Lock()
			s.ended[who] = true
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: %s\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":%q,\"method\":\"ping\"}\n\n", news(1), who)
			fmt.Fprint(w, "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/tools/list_changed\"}\n\n")
			_ = http.NewResponseController(w).Flush()
			s.mu.Unlock()
			pong := s.answerTo(fmt.Sprintf("%q", who))
			s.mu.Lock()
			fmt.Fprintf(w, "data: {\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"who\":%q,\"pong\":%s}}\n\n", msg.ID, who, pong.Result)
			fmt.Fprintf(w, "data: %s\n\n", news(2)) // it comes too late
		}
	default:
		return false
	}
	return msg.Method == "tools/call"
}

// Thirty chats of two repositories use one connection, and all of them count their requests alike. The server forgets the
// session and tells of changed lists meanwhile. Each chat gets what is its own and nothing else, and nothing stays behind.
func TestManyChatsAtOneServer(t *testing.T) {
	server := &crowdServer{
		wireServer: &wireServer{}, refused: map[string]bool{}, reached: map[string]int{},
		hanging: map[string]chan struct{}{}, ended: map[string]bool{},
	}
	server.special = server.serve
	d, _ := startWire(t, server.wireServer, func(m *manifest.Manifest) { m.Repos = twoRepos(m.Servers["notion"]).Repos })
	const rounds = 4
	var all sync.WaitGroup
	for i := range 30 {
		chat := openChat(t, d, []string{"web-app", "api-server"}[i%2], "notion")
		all.Add(1)
		go func() {
			defer all.Done()
			call := func(id int, how string) (who, answer string) {
				who = fmt.Sprintf("chat %d, call %d", i, id)
				got := chat.progressing(t, fmt.Sprint(id), fmt.Sprintf(`{"name":"write","arguments":{"who":%q,"how":%q},"_meta":{"progressToken":%d}}`, who, how, id))
				return who, strings.Join(got, "\n")
			}
			for round := range rounds {
				id := 3 * round
				who, got := call(id, "")
				want := fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"message":%q,"progress":1,"progressToken":%d}}`, who, id) +
					fmt.Sprintf("\n"+`{"jsonrpc":"2.0","id":%d,"result":{"who":%q,"pong":{}}}`, id, who)
				if got != want {
					t.Errorf("%s gets\n%s\nwant\n%s", who, got, want)
				}
				if who, got := call(id+1, "refused"); got != fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":-32602,"message":"Invalid arguments","data":%q}}`, id+1, who) {
					t.Errorf("%s gets %s", who, got)
				}
				stopped := make(chan struct{})
				go func() {
					defer close(stopped)
					if who, got := call(id+2, "hangs"); !strings.Contains(got, "The agent stopped the request") {
						t.Errorf("%s gets %s", who, got)
					}
				}()
				waitFor(t, "a call that hangs", func() bool {
					server.mu.Lock()
					defer server.mu.Unlock()
					return server.reached[fmt.Sprintf("chat %d, call %d", i, id+2)] > 0
				})
				chat.stops(t, fmt.Sprint(id+2))
				<-stopped
			}
		}()
	}
	all.Wait()
	waitFor(t, "the end of all calls at the server", func() bool {
		server.mu.Lock()
		defer server.mu.Unlock()
		return len(server.ended) == 30*rounds
	})
	for who, times := range server.reached {
		if times != 1 {
			t.Errorf("%s reached the server %d times", who, times)
		}
	}
	if n := len(server.heard("initialize")); len(server.reached) != 30*rounds*3 || n < 4 {
		t.Errorf("%d calls in %d sessions", len(server.reached), n)
	}
	d.proxy.askers.Range(func(key, _ any) bool {
		t.Errorf("%v stays behind", key)
		return true
	})
}
