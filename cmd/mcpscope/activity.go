package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/failure"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/term"
)

func setupActivity(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	live := fs.Bool("follow", false, "keep running, and show each request when it happens")
	asJSON := fs.Bool("json", false, "print JSON; with --follow one object per line")
	return func([]string) error {
		if *live {
			return followActivity(*path, *asJSON)
		}
		return showActivity(*path, *asJSON)
	}
}

func showActivity(path string, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, m *manifest.Manifest) error {
		recent, err := bc.Activity(ctx)
		if err != nil {
			return err
		}
		if asJSON {
			return printJSON(recent)
		}
		p := term.New(os.Stdout)
		if len(recent) == 0 {
			p.Printf("No requests since the service started.\n")
			return nil
		}
		rows := make([][]string, len(recent))
		for i, a := range recent {
			rows[i] = activityRow(p, a, catalogName(m, a.Server))
		}
		p.Table("", rows)
		return nil
	})
}

// followActivity prints what the service remembers, and then each new request.
func followActivity(path string, asJSON bool) error {
	return untilStopped(false, func(ctx context.Context, p *term.Printer) {
		table := liveTable{p: p, widths: []int{8, 10, 10, 24, 6, 7}}
		var printed []broker.ActivityEvent // the last ones, because a new connection repeats them
		show := func(m *manifest.Manifest, a broker.ActivityEvent) {
			a.Timestamp = a.Timestamp.UTC() // so that == compares only the time
			if slices.Contains(printed, a) {
				return
			}
			if printed = append(printed, a); len(printed) > 500 {
				printed = slices.Clone(printed[len(printed)-250:])
			}
			if asJSON {
				printLine(p.W, a)
				return
			}
			table.print(activityRow(p, a, catalogName(m, a.Server)))
		}
		m, away := newManifest(), false
		followEvents(ctx, path, func(ev broker.Event) {
			switch {
			case ev.Type == "hello":
				if away {
					warn("mcpscope: the service is back\n")
				}
				away = false
				_ = callService(path, serviceTimeout, func(limited context.Context, bc *broker.Client, now *manifest.Manifest) error {
					m = now
					limited, cancel := context.WithCancel(limited)
					defer cancel()
					defer context.AfterFunc(ctx, cancel)() // Ctrl-C ends it too
					recent, err := bc.Activity(limited)
					for _, a := range recent {
						show(m, a)
					}
					if err == nil && len(printed) == 0 && !asJSON {
						warn("mcpscope: no requests since the service started. Waiting for the first one\n")
					}
					return err
				})
			case ev.Activity != nil:
				show(m, *ev.Activity)
			}
		}, func(reason, fix string) {
			away = true
			warn("mcpscope: %s\n", reason+fix)
		})
	})
}

// liveTable prints one row at a time. A column only grows, so most rows stay in line.
type liveTable struct {
	p      *term.Printer
	widths []int
}

func (t *liveTable) print(row []string) {
	for i := range min(len(row), len(t.widths)) {
		t.widths[i] = max(t.widths[i], term.Width(row[i]))
		row[i] += strings.Repeat(" ", t.widths[i]-term.Width(row[i]))
	}
	t.p.Table("", [][]string{row})
}

func activityRow(p *term.Printer, a broker.ActivityEvent, server string) []string {
	repo, request, source := a.Repo, a.Method, "-"
	if repo == "" { // an old address of a server, which names no repository
		repo = "-"
	}
	if a.Tool != "" {
		request += " " + a.Tool
	}
	if a.CacheStatus == "HIT" || a.CacheStatus == "COALESCED" {
		source = p.Green("cached")
	}
	// The names of the method and the tool are what the agent sent.
	return []string{p.Dim(when(a.Timestamp)), repo, server, term.Clean(request), source, fmt.Sprintf("%d ms", a.LatencyMS), problem(p, a)}
}

// when is the time of a request, with the date if that was not today.
func when(t time.Time) string {
	if t = t.Local(); t.Format(time.DateOnly) != time.Now().Format(time.DateOnly) {
		return t.Format(time.DateTime)
	}
	return clock(t)
}

func problem(p *term.Printer, a broker.ActivityEvent) string {
	switch {
	case a.Blocked != "": // MCPScope did what somebody chose, so nothing failed
		return p.Yellow(a.Reason)
	case a.Reason != "":
		return p.Red(a.Reason)
	case a.Error != "": // a service before 0.4 gives no reason
		return p.Red(failure.Clean(a.Error))
	case a.StatusCode >= 400:
		return p.Red(fmt.Sprintf("HTTP %d", a.StatusCode))
	}
	return ""
}
