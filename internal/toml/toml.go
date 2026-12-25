// Package toml reads TOML, the format of the settings of Codex. It never writes: the renderer
// changes such a file in place, so that the comments and the layout of the user stay.
package toml

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Literal is a number or a date, as it stands in the file.
type Literal string

// Parse returns the groups and values of a document. A group is a map[string]any, a list is a
// []any, and any other value is a string, a bool or a Literal. An error names the line and says in
// plain words what is wrong there. It never shows a value, because that can be a key.
func Parse(src string) (map[string]any, error) {
	r := &reader{src: strings.ReplaceAll(strings.TrimPrefix(src, "\ufeff"), "\r\n", "\n")}
	root := map[string]any{}
	group := root
	for r.skip(" \t\n"); r.pos < len(r.src); r.skip(" \t\n") {
		if r.next("[") {
			group = r.header(root)
		} else {
			r.assign(group)
		}
		if r.skip(" \t"); r.pos < len(r.src) && !r.next("\n") {
			r.fail(r.pos, "there is something behind the value or the name")
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	return root, nil
}

type reader struct {
	src   string
	pos   int
	depth int
	err   error // the first mistake
}

// fail keeps the first mistake and goes to the end of the text, where every loop stops.
func (r *reader) fail(at int, mistake string) {
	if r.err == nil {
		r.err = fmt.Errorf("line %d: %s", 1+strings.Count(r.src[:at], "\n"), mistake)
	}
	r.pos = len(r.src)
}

func (r *reader) next(text string) bool { return strings.HasPrefix(r.src[r.pos:], text) }

func (r *reader) take(text string) bool {
	found := r.next(text)
	if found {
		r.pos += len(text)
	}
	return found
}

// skip goes over the given characters and over comments.
func (r *reader) skip(blank string) {
	for r.pos < len(r.src) {
		if r.next("#") {
			for r.pos < len(r.src) && !r.next("\n") {
				r.pos++
			}
		} else if strings.IndexByte(blank, r.src[r.pos]) < 0 {
			return
		} else {
			r.pos++
		}
	}
}

// header reads [a.b] or [[a.b]] and returns the group that the lines below it fill.
func (r *reader) header(root map[string]any) map[string]any {
	start, end := r.pos, "]"
	if r.take("[["); r.pos > start {
		end = "]]"
	} else {
		r.pos++
	}
	path := r.name()
	if !r.take(end) {
		r.fail(start, "the name of a group is not complete, or has no "+end+" at its end")
	}
	if end == "]" {
		return r.group(start, root, path)
	}
	last := len(path) - 1
	parent, group := r.group(start, root, path[:last]), map[string]any{}
	list, isList := parent[path[last]].([]any)
	if parent[path[last]] != nil && !isList {
		r.fail(start, path[last]+" is set twice")
	}
	parent[path[last]] = append(list, group)
	return group
}

// group walks down from a group and makes what is missing on the way.
func (r *reader) group(at int, from map[string]any, path []string) map[string]any {
	for _, name := range path {
		found := from[name]
		if list, ok := found.([]any); ok && len(list) > 0 {
			found = list[len(list)-1] // the lines below [[a]] fill the last a
		}
		group, ok := found.(map[string]any)
		if !ok && found != nil {
			r.fail(at, name+" is set twice")
			return map[string]any{}
		}
		if group == nil {
			group = map[string]any{}
			from[name] = group
		}
		from = group
	}
	return from
}

// assign reads name = value into a group. The parts of a name with dots are groups in it.
func (r *reader) assign(group map[string]any) {
	start := r.pos
	path := r.name()
	last := path[len(path)-1]
	if r.err == nil && !r.take("=") {
		r.fail(start, "there is no = behind "+last)
	}
	r.skip(" \t")
	value := r.value(start, last, "the value of "+last+" is missing or misspelled, or needs quotes")
	if group = r.group(start, group, path[:len(path)-1]); group[last] != nil {
		r.fail(start, last+" is set twice")
	}
	group[last] = value
}

// name reads the parts of a name such as mcp_servers."my server".url. There is at least one.
func (r *reader) name() (path []string) {
	for {
		r.skip(" \t")
		start := r.pos
		if r.next(`"`) || r.next("'") {
			path = append(path, r.text())
		} else {
			for r.pos < len(r.src) && isBare(r.src[r.pos]) {
				r.pos++
			}
			path = append(path, r.src[start:r.pos])
			if r.pos == start {
				r.fail(start, "a name is missing, or needs quotes")
			}
		}
		r.skip(" \t")
		if !r.take(".") {
			return path
		}
	}
}

func isBare(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// The form of a number or a date does not matter here, only where it ends.
var literal = regexp.MustCompile(`^(?:\d{4}-\d\d-\d\d \d[\d:.Zz+-]*|[+-]?(?:inf|nan)\b|[+-]?\d[\w:.+-]*)`)

// A file of somebody else must not be able to use up the memory.
const maxDepth = 1000

// value reads what stands behind = or in a list. The caller says what is wrong without one.
func (r *reader) value(start int, name, missing string) any {
	if r.depth++; r.depth > maxDepth {
		r.fail(start, "there are too many groups inside each other")
	}
	defer func() { r.depth-- }()
	switch {
	case r.next(`"`) || r.next("'"):
		return r.text()
	case r.next("["):
		return r.list(start, name)
	case r.next("{"):
		return r.inline(name)
	case r.take("true"):
		return true
	case r.take("false"):
		return false
	}
	found := literal.FindString(r.src[r.pos:])
	if r.pos += len(found); found == "" {
		r.fail(start, missing)
	}
	return Literal(found)
}

// list reads [a, b]. It can have several lines and comments. A mistake counts for the whole list,
// because without the closing ] the lines below look like a part of it.
func (r *reader) list(start int, name string) []any {
	items := []any{}
	open := "the list of " + name + " has no ] at its end, or a value in it needs quotes"
	r.pos++
	for {
		if r.skip(" \t\n"); r.take("]") {
			return items
		}
		items = append(items, r.value(start, name, open))
		if r.skip(" \t\n"); !r.take(",") && !r.next("]") {
			r.fail(start, open)
			return items
		}
	}
}

// inline reads { a = 1, b = 2 }.
func (r *reader) inline(name string) map[string]any {
	start, group := r.pos, map[string]any{}
	r.pos++
	for {
		if r.skip(" \t\n"); r.take("}") {
			return group
		}
		if r.pos < len(r.src) && !r.next("[") {
			r.assign(group)
			r.skip(" \t\n")
		}
		if !r.take(",") && !r.next("}") {
			r.fail(start, "the group "+name+" has no } at its end")
			return group
		}
	}
}

var escapes = map[byte]string{'b': "\b", 't': "\t", 'n': "\n", 'f': "\f", 'r': "\r", 'e': "\x1b", '"': `"`, '\\': `\`}

// text reads "a", 'a' and the forms with three quotes, which can have several lines.
func (r *reader) text() string {
	start, quote := r.pos, r.src[r.pos:r.pos+1]
	end := quote
	if r.pos++; r.next(quote + quote) {
		end = quote + quote + quote
		r.pos += 2
		r.take("\n")
	}
	var b strings.Builder
	for r.pos < len(r.src) {
		switch c := r.src[r.pos]; {
		case r.next(end):
			r.pos += len(end)
			for extra := 0; len(end) == 3 && extra < 2 && r.take(quote); extra++ {
				b.WriteString(quote) // one or two more belong to the text
			}
			return b.String()
		case c == '\n' && len(end) == 1:
			r.fail(start, "a text has no "+quote+" at its end")
		case c == '\\' && quote == `"`:
			b.WriteString(r.escape(len(end) == 3))
		default:
			b.WriteByte(c)
			r.pos++
		}
	}
	r.fail(start, "a text has no "+end+" at its end")
	return ""
}

func (r *reader) escape(severalLines bool) string {
	start := r.pos
	if r.pos++; r.pos == len(r.src) {
		return "" // the text has no end either
	}
	c := r.src[r.pos]
	r.pos++
	if text, ok := escapes[c]; ok {
		return text
	}
	if digits := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c]; digits > 0 && r.pos+digits <= len(r.src) {
		if code, err := strconv.ParseUint(r.src[r.pos:r.pos+digits], 16, 32); err == nil {
			r.pos += digits
			return string(rune(code))
		}
	}
	// A \ at the end of a line joins it with the next text.
	rest := strings.TrimLeft(r.src[start+1:], " \t")
	if severalLines && strings.HasPrefix(rest, "\n") {
		r.pos = len(r.src) - len(strings.TrimLeft(rest, " \t\n"))
		return ""
	}
	r.fail(start, `a \ between double quotes needs a second one, as in C:\\tools`)
	return ""
}
