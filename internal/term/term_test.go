package term

import (
	"bytes"
	"testing"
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
