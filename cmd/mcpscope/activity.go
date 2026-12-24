package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/brandonwie/mcpscope/internal/broker"
	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/term"
)

func showActivity(path string, asJSON bool) error {
	return callService(path, serviceTimeout, func(ctx context.Context, bc *broker.Client, _ *manifest.Manifest) error {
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
			rows[i] = activityRow(p, a)
		}
		p.Table("", rows)
		return nil
	})
}

func activityRow(p *term.Printer, a broker.ActivityEvent) []string {
	request := a.Method
	if a.Tool != "" {
		request += " " + a.Tool
	}
	source := "-"
	if a.CacheStatus == "HIT" || a.CacheStatus == "COALESCED" {
		source = p.Green("cached")
	}
	return []string{p.Dim(a.Timestamp.Local().Format(time.TimeOnly)), a.Server, request, source, fmt.Sprintf("%d ms", a.LatencyMS), problem(p, a)}
}

func problem(p *term.Printer, a broker.ActivityEvent) string {
	switch {
	case a.Error != "":
		return p.Red(a.Error)
	case a.StatusCode >= 400:
		return p.Red(fmt.Sprintf("HTTP %d", a.StatusCode))
	}
	return ""
}
