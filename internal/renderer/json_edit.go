package renderer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/brandonwie/mcpscope/internal/scanner"
)

var errNotJSON = errors.New("not plain JSON (it has comments or an error)")

// JSONDoc edits a JSON file as text. A file that MCPScope shares with its owner keeps the
// order of its keys, its indentation and its numbers, and only the entries that change are
// written. encoding/json alone would sort and reformat the whole file.
type JSONDoc struct {
	mark []byte // a byte order mark in front of the text
	src  []byte
	unit string // one step of indentation
	nl   string // the line end of the file
}

// jsonMember is one "key": value of an object, as offsets into the text.
type jsonMember struct {
	key               string
	start, value, end int
}

// jsonLevel is an object in the text and how its members are laid out.
type jsonLevel struct {
	at     int
	lines  bool   // each member has a line of its own
	indent string // before each member: the indentation, or the space inside one line
	outer  string // the indentation of the closing bracket
}

// ParseJSON reads the text of a JSON file. An empty file counts as an empty object. JSON with
// comments is an error, because editing it could lose them.
func ParseJSON(src []byte) (*JSONDoc, error) {
	text := scanner.WithoutMark(src)
	mark, src := src[:len(src)-len(text)], text
	if len(bytes.TrimSpace(src)) == 0 {
		src = []byte("{}\n")
	}
	if !json.Valid(src) {
		return nil, errNotJSON
	}
	d := &JSONDoc{mark: mark, src: bytes.Clone(src), unit: "  ", nl: "\n"}
	if bytes.Contains(src, []byte("\r\n")) {
		d.nl = "\r\n"
	}
	if d.src[skipSpace(d.src, 0)] != '{' {
		return nil, errors.New("not a JSON object")
	}
	if top := d.root(); top.lines && top.indent != "" {
		d.unit = top.indent
	}
	return d, nil
}

// Bytes returns the text of the file.
func (d *JSONDoc) Bytes() []byte { return slices.Concat(d.mark, d.src) }

func skipSpace(src []byte, i int) int {
	for i < len(src) && (src[i] == ' ' || src[i] == '\t' || src[i] == '\r' || src[i] == '\n') {
		i++
	}
	return i
}

// stringEnd returns the offset behind the string that starts at i. The text is valid JSON.
func stringEnd(src []byte, i int) int {
	for i++; src[i] != '"'; i++ {
		if src[i] == '\\' {
			i++
		}
	}
	return i + 1
}

// valueEnd returns the offset behind the value that starts at i. The text is valid JSON.
func valueEnd(src []byte, i int) int {
	depth := 0
	for i < len(src) {
		switch src[i] {
		case '"':
			i = stringEnd(src, i)
		case '{', '[':
			depth++
			i++
			continue
		case '}', ']':
			depth--
			i++
		case ',', ':', ' ', '\t', '\r', '\n':
			i++
			continue
		default: // a number, true, false or null
			for i < len(src) && !bytes.ContainsRune([]byte(",]} \t\r\n"), rune(src[i])) {
				i++
			}
		}
		if depth == 0 {
			return i
		}
	}
	return i
}

func (d *JSONDoc) members(at int) []jsonMember {
	var out []jsonMember
	for i := skipSpace(d.src, at+1); d.src[i] != '}'; {
		if d.src[i] == ',' {
			i = skipSpace(d.src, i+1)
		}
		m := jsonMember{start: i}
		i = stringEnd(d.src, i)
		_ = json.Unmarshal(d.src[m.start:i], &m.key)
		m.value = skipSpace(d.src, skipSpace(d.src, i)+1) // behind the colon
		m.end = valueEnd(d.src, m.value)
		out = append(out, m)
		i = skipSpace(d.src, m.end)
	}
	return out
}

// member finds a key. Of a key that is there twice, the last one counts, as in every parser.
func (d *JSONDoc) member(at int, key string) (jsonMember, bool) {
	ms := d.members(at)
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].key == key {
			return ms[i], true
		}
	}
	return jsonMember{}, false
}

func (d *JSONDoc) root() jsonLevel {
	return d.level(skipSpace(d.src, 0), jsonLevel{lines: true})
}

func (d *JSONDoc) level(at int, parent jsonLevel) jsonLevel {
	lv := jsonLevel{at: at, lines: parent.lines, outer: parent.indent}
	if ms := d.members(at); len(ms) > 0 {
		lead := string(d.src[at+1 : ms[0].start])
		nl := strings.LastIndexByte(lead, '\n')
		lv.lines, lv.indent = nl >= 0, lead[nl+1:]
	} else if lv.lines {
		lv.indent = parent.indent + d.unit
	}
	return lv
}

// object goes down to the object at path. It returns the deepest one that exists and the
// parts that are missing below it. A part that is null counts as missing.
func (d *JSONDoc) object(path []string) (jsonLevel, []string, error) {
	lv := d.root()
	for i, part := range path {
		m, ok := d.member(lv.at, part)
		if !ok || string(d.src[m.value:m.end]) == "null" {
			return lv, path[i:], nil
		}
		if d.src[m.value] != '{' {
			return lv, nil, fmt.Errorf("%q is not a group of settings", part)
		}
		lv = d.level(m.value, lv)
	}
	return lv, nil, nil
}

// Entries returns the names in the object at path, in the order of the file, and their
// values as they are written there. A missing object has no entries.
func (d *JSONDoc) Entries(path ...string) ([]string, map[string]json.RawMessage, error) {
	values := map[string]json.RawMessage{}
	lv, missing, err := d.object(path)
	if err != nil || len(missing) > 0 {
		return nil, values, err
	}
	var names []string
	for _, m := range d.members(lv.at) {
		if _, twice := values[m.key]; !twice {
			names = append(names, m.key)
		}
		values[m.key] = bytes.Clone(d.src[m.value:m.end])
	}
	return names, values, nil
}

// Twice returns the names that are there more than once in the object at path. An agent uses the last one, but its
// owner can mean another one. So MCPScope leaves all of them alone, unless it wrote the last one itself.
func (d *JSONDoc) Twice(path ...string) (names []string) {
	lv, missing, err := d.object(path)
	if err != nil || len(missing) > 0 {
		return nil
	}
	seen := map[string]int{}
	for _, m := range d.members(lv.at) {
		if seen[m.key]++; seen[m.key] == 2 {
			names = append(names, m.key)
		}
	}
	return names
}

// TwiceReason says why MCPScope does not touch such entries of a file.
func TwiceReason(names []string) string {
	return "the file has " + entryList(names) + " twice, and MCPScope does not know which one counts for you. Delete the other one"
}

// Set writes one entry into the object at path and makes the objects that are missing on the
// way; made says how many. A new entry goes behind the last of the names in order that come
// before it there, or to the end without an order.
func (d *JSONDoc) Set(path []string, key string, value any, order ...string) (made int, err error) {
	lv, missing, err := d.object(path)
	if err != nil {
		return 0, err
	}
	for i := len(missing) - 1; i >= 0; i-- {
		value = map[string]any{key: value}
		key = missing[i]
		order = nil
	}
	text := d.text(value, lv)
	if m, ok := d.member(lv.at, key); ok {
		d.splice(m.value, m.end, text)
		return len(missing), nil
	}
	name := bytes.TrimSpace(encodeNoEscape(key))
	ms := d.members(lv.at)
	colon, lead := ": ", lv.indent
	if lv.lines {
		lead = d.nl + lv.indent
	} else if len(ms) > 0 {
		colon = string(d.src[stringEnd(d.src, ms[0].start):ms[0].value])
	}
	entry := string(name) + colon + string(text)
	pos := len(ms)
	if place := slices.Index(order, key); place >= 0 {
		pos = 0
		for _, before := range order[:place] {
			if i := slices.IndexFunc(ms, func(m jsonMember) bool { return m.key == before }); i >= 0 {
				pos = i + 1
			}
		}
	}
	switch {
	case len(ms) == 0 && lv.lines:
		d.splice(lv.at, valueEnd(d.src, lv.at), []byte("{"+lead+entry+d.nl+lv.outer+"}"))
	case len(ms) == 0:
		d.splice(lv.at, valueEnd(d.src, lv.at), []byte("{"+entry+"}"))
	case pos == len(ms):
		d.splice(ms[pos-1].end, ms[pos-1].end, []byte(","+lead+entry))
	default:
		d.splice(ms[pos].start, ms[pos].start, []byte(entry+","+lead))
	}
	return len(missing), nil
}

// Drop removes an entry and reports whether it was there. When it is there twice, the last one leaves, because
// that is the one that counts. The user can have made the other one.
func (d *JSONDoc) Drop(path []string, key string) bool {
	lv, missing, err := d.object(path)
	if err != nil || len(missing) > 0 {
		return false
	}
	ms := d.members(lv.at)
	i := len(ms) - 1
	for i >= 0 && ms[i].key != key {
		i--
	}
	switch {
	case i < 0:
		return false
	case len(ms) == 1:
		d.splice(lv.at+1, valueEnd(d.src, lv.at)-1, nil)
	case i == 0:
		d.splice(ms[0].start, ms[1].start, nil)
	default:
		d.splice(ms[i-1].end, ms[i].end, nil)
	}
	return true
}

// DropEmpty removes the innermost n objects of path, from the inside, as long as they are
// empty. It takes back what Set made, and another one with the same name stays. One of them can be gone already.
func (d *JSONDoc) DropEmpty(path []string, n int) {
	for ; n > 0 && len(path) > 0; n-- {
		lv, missing, err := d.object(path)
		if err != nil || len(missing) == 0 && len(d.members(lv.at)) > 0 {
			return
		}
		name := path[len(path)-1]
		if path = path[:len(path)-1]; len(missing) == 0 {
			d.Drop(path, name)
		}
	}
}

func (d *JSONDoc) splice(from, to int, text []byte) {
	d.src = slices.Concat(d.src[:from], text, d.src[to:])
}

// text writes a value in the layout of the object that it goes into. A json.RawMessage that
// already has this layout, such as an entry that comes back from a backup, stays as it is.
func (d *JSONDoc) text(value any, lv jsonLevel) []byte {
	if raw, ok := value.(json.RawMessage); ok {
		nl := bytes.LastIndexByte(raw, '\n')
		if nl < 0 || lv.lines && string(raw[nl+1:max(nl+1, len(raw)-1)]) == lv.indent {
			return raw
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if lv.lines {
		enc.SetIndent(lv.indent, d.unit)
	}
	_ = enc.Encode(value)
	return bytes.ReplaceAll(bytes.TrimRight(buf.Bytes(), "\n"), []byte("\n"), []byte(d.nl))
}
