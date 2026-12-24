package term

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"unicode"
)

func TestTableAlignsColouredCells(t *testing.T) {
	var plain, coloured bytes.Buffer
	for _, p := range []*Printer{{W: &plain}, {W: &coloured, Colour: true}} {
		p.Table("  ", [][]string{{p.Green("on"), "notion", "66 tools"}, {p.Dim("off"), "linear", ""}})
	}
	want := "  on   notion  66 tools\n  off  linear\n"
	if plain.String() != want {
		t.Fatalf("plain table = %q, want %q", plain.String(), want)
	}
	if got := coloured.String(); Width(got) != Width(want) || got == want {
		t.Fatalf("coloured table does not align with the plain one: %q", got)
	}
}

// A server, a file or a Git branch can hold any character. None of them may clear the screen,
// set the title of the window, write over another line or start a line of its own.
func TestTextFromOutsideCannotSteerTheTerminal(t *testing.T) {
	const outside = "a\x1b[2J\x1b]0;title\x07b\r\nc\u009b1Ad\u202ee\x7ff\tg\x9b"
	for _, colour := range []bool{false, true} {
		var out bytes.Buffer
		p := &Printer{W: &out, Colour: colour}
		p.Printf("%s %s %v %d\n", outside, p.Red(outside), errors.New(outside), 7)
		p.Table("  ", [][]string{{outside, p.Bold("x " + p.Green(outside)), "end"}, {"b", "c", "end"}})
		text := out.String()
		if colour {
			for _, code := range []string{"\x1b[0m", "\x1b[1m", "\x1b[31m", "\x1b[32m"} { // the printer's own
				if !strings.Contains(text, code) {
					t.Errorf("the colour code %q is gone from %q", code, text)
				}
				text = strings.ReplaceAll(text, code, "")
			}
		}
		lines := strings.Split(text, "\n")
		if len(lines) != 4 {
			t.Fatalf("printed %d lines instead of 3: %q", len(lines)-1, text)
		}
		for _, r := range text {
			if r != '\n' && (unicode.IsControl(r) || r == '\u202e') {
				t.Errorf("%q (colour %v) went to the terminal: %q", r, colour, text)
			}
		}
		if !strings.Contains(text, "a␛[2J␛]0;title␇b␍␊c") { // a person can see that something was there
			t.Errorf("no visible sign in %q", text)
		}
		first, _, _ := strings.Cut(lines[1], "end")
		if second, _, _ := strings.Cut(lines[2], "end"); Width(first) != Width(second) {
			t.Errorf("the columns do not line up:\n%s", text)
		}
	}
}
