// Command mcpscope is the command line tool, the background service and the stdio shim.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/brandonwie/mcpscope/internal/term"
	"github.com/brandonwie/mcpscope/internal/version"
)

func main() { os.Exit(exitCode(run(os.Args[1:]))) }

// exitCode reports err. A wrong command line gives 2 and a failure gives 1, so that a
// script can tell a typing mistake from a service that is down.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	fmt.Fprintf(os.Stderr, "mcpscope: %s\n", cleanLines(err.Error()))
	var wrong *usageError
	if errors.As(err, &wrong) {
		return 2
	}
	return 1
}

// cleanLines is term.Clean for the text of an error, which can have several lines. It can also
// repeat what a server or a file said.
func cleanLines(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = term.Clean(line)
	}
	return strings.Join(lines, "\n")
}

func run(args []string) error {
	if len(args) == 0 {
		return printHelp()
	}
	name, rest := args[0], args[1:]
	switch name {
	case "-h", "-help", "--help":
		name = "help"
	case "-version", "--version":
		if err := checkArgs(nil, rest); err != nil {
			return err
		}
		fmt.Printf("mcpscope %s\n", version.Version)
		return nil
	case "__complete": // for the scripts of `mcpscope completion`, so it is in no list
		return printCandidates(rest)
	}
	c, err := findCommand(name)
	if err != nil {
		return err
	}
	return c.run(rest)
}

// say prints a text for people. The arguments can come from a server or a file: see term.Clean.
func say(format string, args ...any) { term.New(os.Stdout).Printf(format, args...) }

// warn is say for what must not get between the output that a program reads.
func warn(format string, args ...any) { term.New(os.Stderr).Printf(format, args...) }

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
