package migrate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/brandonwie/mcpscope/internal/renderer"
)

// The service gives a new worktree its first files without the lock, also in the middle of a change. They are no part of
// the change. When it goes back, the service makes them fit again, or it takes them away.
func TestTheServiceBeginsInTheMiddleOfAChange(t *testing.T) {
	for _, connected := range []bool{false, true} {
		for step := 1; step <= 4; step++ {
			for _, fails := range []bool{false, true} {
				t.Run(fmt.Sprintf("connected %v, step %d, fails %v", connected, step, fails), func(t *testing.T) {
					s := newSandbox(t)
					s.save(catalog("notion", "linear"))
					web, login := s.newRepo("web-app"), s.at("web-app-login")
					if connected {
						s.connect(web, with("notion"))
					}
					var empty map[string]string
					var begun *renderer.Begun
					change := func() (err error) {
						s.meanwhile(step, func() {
							s.worktree(web, "web-app-login")
							empty = s.tree(login)
							begun = renderer.Begin(s.settings(), "web-app", login, renderer.Options{StateDir: s.state})
						}, func() { _, err = Adopt(s.options(web, with("notion", "linear"))) })
						return err
					}
					if fails {
						s.mentions(s.failingLast(4, func() {}, func(int) {}, change), "nothing was changed", "the disk is full")
					} else {
						s.must(change())
						if rep := s.restore(s.last().ID); len(rep.Skipped) != 0 {
							t.Errorf("the restore left something: %+v", rep.Skipped)
						}
					}

					if !connected {
						if begun != nil {
							s.must(begun.TakeBack(func() error { return nil }))
						}
						s.same("without the repository", s.tree(login), empty)
						return
					}
					rep, err := renderer.Render(s.settings(), renderer.Options{StateDir: s.state, EnsureExclude: true, Begun: []*renderer.Begun{begun}})
					if s.must(err); rep.Refused {
						t.Errorf("the service refused a file: %+v", rep.Actions)
					}
					for _, file := range []string{".mcp.json", ".codex/config.toml", ".opencode/opencode.json", ".agents/plugins/mcpscope-repo/mcp_config.json"} {
						if text := s.read(login + "/" + file); !strings.Contains(text, "/s/notion") || strings.Contains(text, "/s/linear") {
							t.Errorf("%s does not fit the settings from before: %s", file, text)
						}
					}
				})
			}
		}
	}
}
