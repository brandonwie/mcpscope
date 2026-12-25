package words

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

// What Go says about a JSON text, and what helps the person who wrote it. The first match counts.
// The words differ a little between the versions of Go.
var jsonMistakes = []struct{ from, to string }{
	{"character '/'", "a comment is not allowed in this file"},
	{"'}' looking for beginning of object key", "there is a comma too many"},
	{"']' looking for beginning of value", "there is a comma too many"},
	{"unexpected end", "the file ends too early, so a } or ] is missing"},
	{"beginning of object key", "a name in double quotes is missing"},
	{"beginning of value", "a value is missing or needs double quotes"},
	{"after object key:value pair", "a comma or a } is missing"},
	{"after object key", "a name has no : behind it"},
	{"after array element", "a comma or a ] is missing"},
	{"after top-level value", "there is something behind the last }"},
	{"escape", `a \ in a text needs a second one, as in C:\\tools`},
	{"in string", `a text has no " at its end`},
	{"", "a value is misspelled or needs double quotes"},
}

var jsonKinds = map[string]string{"array": "a list", "object": "a group in { }", "string": "a text", "number": "a number", "bool": "true or false"}

// ByteOrderMark is the mistake of a file that some Windows programs save.
const ByteOrderMark = "the file starts with a byte order mark (BOM), so save it as UTF-8 without one"

// JSONMistake says what is wrong in a JSON text and in which line. The messages of Go itself name
// its own types and the states of its reader.
func JSONMistake(raw []byte, err error) string {
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	text, at := err.Error(), int64(0)
	if bytes.HasPrefix(raw, []byte("\ufeff")) {
		return ByteOrderMark
	} else if errors.As(err, &syntax) {
		at = syntax.Offset
		for _, m := range jsonMistakes {
			if strings.Contains(syntax.Error(), m.from) {
				text = m.to
				break
			}
		}
	} else if errors.As(err, &kind) {
		at = kind.Offset
		found, _, _ := strings.Cut(kind.Value, " ") // "number 1.5"
		text = fmt.Sprintf("%s must not be %s", kind.Field, jsonKinds[found])
		if kind.Field == "" {
			text = "the file must start with {"
		}
	}
	if 0 < at && at <= int64(len(raw)) {
		return fmt.Sprintf("line %d: %s", 1+bytes.Count(raw[:at-1], []byte("\n")), text)
	}
	return text
}

// Damage says where a settings file is damaged and why. It follows the word damaged. err is from
// loading the file.
func Damage(path string, err error) string {
	if inner := errors.Unwrap(err); inner != nil {
		err = inner // without the path
	}
	raw, _ := os.ReadFile(path)
	text := JSONMistake(raw, err)
	if strings.HasPrefix(text, "line ") {
		return " in " + text
	}
	return ": " + text
}

// FileError says why a file or folder cannot be opened, without its path: the message around it
// names the file already.
func FileError(err error) string {
	var problem *fs.PathError
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "your user may not read it"
	case errors.Is(err, syscall.EISDIR):
		return "it is a folder and not a file"
	case errors.As(err, &problem):
		return problem.Err.Error()
	}
	return err.Error()
}
