package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/cache"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/term"
)

func setupCache(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	server := fs.String("server", "", "clear: only the answers of this `server`")
	tier2 := fs.String("tier2", "", "mode: keep read-only tool results: `on|off`")
	asJSON := jsonFlag(fs)
	return func(args []string) error {
		verb := args[0]
		if len(args) == 2 {
			switch verb {
			case "stats":
				return usagef("stats takes no name, because it counts the answers of all servers")
			case "clear":
				return usagef("clear takes no name. For one server use: mcpscope cache clear --server %s", args[1])
			}
		}
		call := func(use func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error) error {
			return callService(*path, 10*time.Second, use)
		}
		switch verb {
		case "stats":
			return call(func(ctx context.Context, bc *broker.Client, _ *manifest.Manifest) error {
				st, err := bc.CacheStats(ctx)
				if err != nil || *asJSON {
					return printResult(st, err)
				}
				printCache(term.New(os.Stdout), st)
				return nil
			})
		case "clear":
			return call(func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) (err error) {
				id := "" // of all servers
				if *server != "" {
					if id, err = serviceID(m, *server); err != nil {
						return err
					}
				}
				n, err := bc.ClearCache(ctx, id)
				if err != nil || *asJSON {
					return printResult(map[string]any{"cleared": n, "server": *server}, err)
				}
				say("Cleared %s. The next requests go to the servers.\n", count(n, "cached answer", "cached answers"))
				return nil
			})
		}
		word, err := oneOf(args[1:], "tier2", strings.TrimSpace(*tier2))
		if err != nil {
			return err
		}
		keep, err := parseSwitch(word)
		if err != nil {
			return err
		}
		return call(func(ctx context.Context, bc *broker.Client, _ *manifest.Manifest) error {
			st, err := bc.SetCacheMode(ctx, keep)
			if err != nil || *asJSON {
				return printResult(st, err)
			}
			if keep {
				say("The cache now also keeps read-only tool results for a short time.\n")
			} else {
				say("The cache no longer keeps read-only tool results. It still keeps the lists of tools.\n")
			}
			return nil
		})
	}
}

// printResult prints v as JSON unless the call that made it failed.
func printResult(v any, err error) error {
	if err != nil {
		return err
	}
	return printJSON(v)
}

func printCache(p *term.Printer, st *cache.Stats) {
	reads := "not kept"
	if st.Tier2Enabled {
		reads = "kept"
	}
	if st.ShadowHits > 0 {
		reads += fmt.Sprintf(" (keeping them would have answered %s)", count(int(st.ShadowHits), "request", "requests"))
	}
	p.Table("", [][]string{
		{"answers in the cache", fmt.Sprintf("%d of %d", st.Entries, st.MaxEntries)},
		{"requests from the cache", fmt.Sprint(st.Hits + st.Coalesced)},
		{"requests to the servers", fmt.Sprint(st.Misses)},
		{"saved", fmt.Sprintf("%d KB", st.BytesSaved/1024)},
		{"read-only tool results", reads},
	})
}
