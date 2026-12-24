package main

import (
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/brandonwie/mcpscope/internal/manifest"
	"github.com/brandonwie/mcpscope/internal/term"
)

func setupHelp(*flag.FlagSet) action {
	return func(args []string) error {
		if len(args) == 0 {
			return printHelp()
		}
		c, err := findCommand(args[0])
		if err != nil {
			return err
		}
		return c.printHelp()
	}
}

func printHelp() error {
	p := term.New(os.Stdout)
	p.Printf("MCPScope signs in once to each MCP server and decides which repositories can use it.\n\n")
	p.Printf("%s mcpscope <command> [flags]\n", p.Bold("Usage:"))
	groups := commandTable()
	width := 0 // the same in every group, so that all summaries line up
	for _, g := range groups {
		for _, c := range g.commands {
			width = max(width, len(c.label()))
		}
	}
	for _, g := range groups {
		p.Printf("\n%s\n", p.Bold(g.title))
		rows := make([][]string, len(g.commands))
		for i, c := range g.commands {
			rows[i] = []string{fmt.Sprintf("%-*s", width, c.label()), c.summary}
		}
		p.Table("  ", rows)
	}
	p.Printf("\nSee the flags and an example of a command with: mcpscope help <command>\n")
	return nil
}

// label is the name in the command list. Long lists of actions stay in the help of the command.
func (c command) label() string {
	if c.args == "" || c.wraps || strings.Contains(c.args, "|") {
		return c.name
	}
	return c.name + " " + c.args
}

func (c command) printHelp() error {
	p := term.New(os.Stdout)
	p.Printf("%s.\n", c.summary)
	if c.about != "" {
		fmt.Fprintln(p.W, "\n"+c.about) // Printf would show its line breaks as signs
	}
	p.Printf("\n%s\n  %s\n", p.Bold("Usage"), c.usage())
	var rows [][]string
	fs, _ := c.flags()
	fs.VisitAll(func(f *flag.Flag) { rows = append(rows, flagHelp(f)) })
	if len(rows) > 0 {
		p.Printf("\n%s\n", p.Bold("Flags"))
		p.Table("  ", rows)
	}
	p.Printf("\n%s\n  %s\n", p.Bold("Example"), c.example)
	return nil
}

func flagHelp(f *flag.Flag) []string {
	value, usage := flag.UnquoteUsage(f)
	if isSwitch(f) {
		return []string{"--" + f.Name, usage}
	}
	if !strings.Contains(value, "|") {
		value = strings.ToUpper(value)
	}
	if f.DefValue != "" {
		usage += " (default " + tilde(f.DefValue) + ")"
	}
	return []string{"--" + f.Name + " " + value, usage}
}

// tilde shortens a path in the home folder for display.
func tilde(path string) string {
	return strings.Replace(manifest.ContractHome(path), "$HOME", "~", 1)
}

func tildes(paths []string) (short []string) {
	for _, path := range paths {
		short = append(short, tilde(path))
	}
	return short
}

var plainPath = regexp.MustCompile(`^[\w~/.,:@%+-]+$`)

// shellPath is a path for a command that people copy into a shell.
func shellPath(path string) string {
	if short := tilde(path); plainPath.MatchString(short) {
		return short
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
