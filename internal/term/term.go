// Package term writes aligned, optionally coloured text for people.
package term

import (
	"fmt"
	"io"
	"os"
	"strings"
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

func (p *Printer) sgr(code, s string) string {
	if !p.Colour || s == "" {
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

// Printf writes formatted text.
func (p *Printer) Printf(format string, args ...any) { fmt.Fprintf(p.W, format, args...) }

// Table writes rows in aligned columns, two spaces apart, after indent. Cells may
// hold colour codes. The last column is not padded.
func (p *Printer) Table(indent string, rows [][]string) {
	var widths []int
	for _, row := range rows {
		for i, cell := range row {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], Width(cell))
		}
	}
	for _, row := range rows {
		var b strings.Builder
		b.WriteString(indent)
		for i, cell := range row {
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
