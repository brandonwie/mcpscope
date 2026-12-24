package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/term"
)

// Variables, so that a test can play a service that comes and goes without real waiting.
var (
	watchEvents = broker.WatchEvents
	wait        = func(ctx context.Context, d time.Duration) {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	}
)

func setupEvents(fs *flag.FlagSet) action {
	path := manifestFlag(fs)
	untilStdin := fs.Bool("exit-on-stdin-close", false, "end when standard input closes, for a program that starts this command")
	asJSON := jsonFlag(fs)
	return func([]string) error {
		return untilStopped(*untilStdin, func(ctx context.Context, p *term.Printer) {
			names := newManifest()
			show := func(ev broker.Event) {
				if ev.Type != "activity" { // the names can be new after every other event
					if m, err := manifest.Load(*path); err == nil {
						names = m
					}
				}
				printEvent(p, names, ev)
			}
			lost := func(reason, fix string) {
				p.Printf("%s  %s  %s\n", p.Dim(clock(time.Now())), p.Yellow("offline  "), reason+fix)
			}
			if *asJSON {
				show = func(ev broker.Event) { printLine(p.W, ev) }
				lost = func(reason, _ string) {
					show(broker.Event{Type: "offline", Time: time.Now().UTC(), Error: reason})
				}
			}
			followEvents(ctx, *path, show, lost)
		})
	}
}

// followEvents reads the event stream of the service until ctx ends. It connects again by
// itself, and calls lost once for each time that the service is away.
func followEvents(ctx context.Context, path string, emit func(broker.Event), lost func(reason, fix string)) {
	const first, longest = 250 * time.Millisecond, 5 * time.Second
	pause, away := first, false
	for {
		// Read the manifest again each time: it can move the socket, or be new.
		bc, err := serviceClient(path)
		if err == nil {
			err = watchEvents(ctx, bc.SocketPath, func(ev broker.Event) {
				pause, away = first, false
				emit(ev)
			})
		}
		if ctx.Err() != nil {
			return
		}
		if !away {
			away = true
			lost(streamEnd(err))
		}
		wait(ctx, pause)
		if ctx.Err() != nil {
			return
		}
		pause = min(2*pause, longest)
	}
}

// streamEnd says why there is no stream, and what a person can do when it needs that.
func streamEnd(err error) (reason, fix string) {
	if reason, fix = outage(err); reason != "" {
		return reason, fix
	}
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return "the service closed the connection", ""
	}
	return err.Error(), restartHint() // such as a service that is too old to have a stream
}

// untilStopped runs work until somebody ends the command: with a signal, by closing its
// output, or, with untilStdin, by closing its input. All of these are a normal end.
func untilStopped(untilStdin bool, work func(ctx context.Context, p *term.Printer)) error {
	signal.Ignore(syscall.SIGPIPE) // else a closed output kills the process before Write returns
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if untilStdin {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			stop()
		}()
	}
	go func() {
		if readerGone(os.Stdout) {
			stop()
		}
	}()
	p := term.New(os.Stdout)
	out := &watchedOutput{w: p.W, stop: stop}
	p.W = out
	done := make(chan error, 1)
	go func() {
		work(ctx, p)
		done <- out.err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	select {
	case err := <-done:
		return err
	case <-time.After(time.Second): // a write waits for a reader that hangs
		return nil
	}
}

// readerGone waits until nobody can read what this command writes to f. The next write would find
// that out too, but it can be hours away. It returns false when f has no reader that can go.
func readerGone(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&(os.ModeNamedPipe|os.ModeSocket) != 0 && waitForHangup(int(f.Fd())) == nil
}

// watchedOutput ends the command after the first write that fails.
type watchedOutput struct {
	w    io.Writer
	stop func()
	err  error // stays nil when the reader is gone, because that is a normal end
}

func (o *watchedOutput) Write(b []byte) (int, error) {
	n, err := o.w.Write(b)
	if err != nil {
		if o.err == nil && !errors.Is(err, syscall.EPIPE) {
			o.err = err
		}
		o.stop()
	}
	return n, err
}

// printLine writes v as one line of JSON, in one piece, so that a reader has it at once.
func printLine(w io.Writer, v any) {
	if line, err := json.Marshal(v); err == nil {
		_, _ = w.Write(append(line, '\n'))
	}
}

// The parts of the state, in the words that people see.
var topicNames = map[string]string{"config": "settings", "auth": "sign-in"}

func printEvent(p *term.Printer, m *manifest.Manifest, ev broker.Event) {
	word, detail := ev.Type, ""
	switch ev.Type {
	case "hello":
		word, detail = p.Green("connected"), "service "+build(ev.Version, ev.Commit)
	case "change":
		word = "changed  "
		var names []string
		for _, topic := range ev.Topics {
			if name := topicNames[topic]; name != "" {
				topic = name
			}
			names = append(names, topic)
		}
		detail = join(names)
	case "activity":
		word = "request  "
		if ev.Activity != nil {
			row := activityRow(p, *ev.Activity, catalogName(m, ev.Activity.Server))
			detail = strings.TrimSpace(strings.Join(row[1:], "  "))
		}
	}
	p.Printf("%s  %s  %s\n", p.Dim(clock(ev.Time)), word, detail)
}

func clock(t time.Time) string { return t.Local().Format(time.TimeOnly) }

func build(ver, commit string) string {
	if commit == "" {
		return ver
	}
	return fmt.Sprintf("%s (%s)", ver, commit)
}
