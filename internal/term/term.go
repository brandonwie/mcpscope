// Package term writes aligned, optionally coloured text for people.
package term

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Printer writes to one stream. Colour is on only for a terminal without NO_COLOR.
type Printer struct {
	W      io.Writer
	Colour bool
}

// New returns a Printer for f.
func New(f *os.File) *Printer {
	fi, err := f.Stat()
	tty := err == nil && fi.Mode()&os.ModeCharDevice != 0
	return &Printer{W: f, Colour: tty && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"}
}

// Clean makes a text from outside safe for a terminal. A server, a file or a Git branch can hold
// control characters, and those could clear the screen, write over another line or start one that
// looks like ours. Each of them, also a line break, becomes a visible sign.
func Clean(s string) string { return strings.Map(visible, s) }

func visible(r rune) rune {
	switch {
	case r < ' ':
		return '\u2400' + r // the picture of the character: ␛ for Escape, ␊ for a line break
	case r == '\x7f':
		return '␡'
	case unicode.IsControl(r), unicode.In(r, unicode.Bidi_Control, unicode.Zl, unicode.Zp):
		return unicode.ReplacementChar
	}
	return r
}

// colourCode matches the codes that a Printer writes.
var colourCode = regexp.MustCompile(`\x1b\[(?:[012]|3[1236])m`)

// clean is Clean for a text that can already hold colour codes of p.
func (p *Printer) clean(s string) string {
	if !p.Colour {
		return Clean(s)
	}
	var b strings.Builder
	end := 0
	for _, code := range colourCode.FindAllStringIndex(s, -1) {
		b.WriteString(Clean(s[end:code[0]]) + s[code[0]:code[1]])
		end = code[1]
	}
	return b.String() + Clean(s[end:])
}

func (p *Printer) sgr(code, s string) string {
	if s = p.clean(s); !p.Colour || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p *Printer) Bold(s string) string   { return p.sgr("1", s) }
func (p *Printer) Dim(s string) string    { return p.sgr("2", s) }
func (p *Printer) Red(s string) string    { return p.sgr("31", s) }
func (p *Printer) Green(s string) string  { return p.sgr("32", s) }
func (p *Printer) Yellow(s string) string { return p.sgr("33", s) }
func (p *Printer) Cyan(s string) string   { return p.sgr("36", s) }

// Printf writes formatted text. It cleans the arguments, so only the format can break a line.
func (p *Printer) Printf(format string, args ...any) {
	for i, arg := range args {
		switch v := arg.(type) {
		case string:
			args[i] = p.clean(v)
		case error:
			args[i] = p.clean(v.Error())
		}
	}
	fmt.Fprintf(p.W, format, args...)
}

// Table writes rows in aligned columns, two spaces apart, after indent. Cells may
// hold colour codes, and it cleans the rest of them. The last column is not padded.
func (p *Printer) Table(indent string, rows [][]string) {
	var widths []int
	for _, row := range rows {
		for i, cell := range row {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], Width(p.clean(cell)))
		}
	}
	for _, row := range rows {
		var b strings.Builder
		b.WriteString(indent)
		for i, cell := range row {
			cell = p.clean(cell)
			b.WriteString(cell)
			if i < len(row)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-Width(cell)+2))
			}
		}
		fmt.Fprintln(p.W, strings.TrimRight(b.String(), " "))
	}
}

// Width counts the characters of s without colour codes.
func Width(s string) int {
	n := 0
	for {
		i := strings.Index(s, "\x1b[")
		if i < 0 {
			return n + utf8.RuneCountInString(s)
		}
		n += utf8.RuneCountInString(s[:i])
		end := strings.IndexByte(s[i:], 'm')
		if end < 0 {
			return n
		}
		s = s[i+end+1:]
	}
}
