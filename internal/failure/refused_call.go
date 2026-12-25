package failure

import "fmt"

// RefusedCall is a request of an agent that a server refused with HTTP 401 or 403, although it shows its
// tools to everybody. The service tells the last one of each server.
type RefusedCall struct {
	Method       string `json:"method"`
	Tool         string `json:"tool,omitempty"` // of tools/call
	HTTPStatus   int    `json:"http_status"`
	OffersSignIn bool   `json:"offers_sign_in"` // somebody can sign in at this server
}

func (c RefusedCall) what() (kind, name string) {
	if c.Tool != "" {
		return "tool", c.Tool
	}
	return "request", c.Method
}

// String says what the server did, for a sentence that names the server.
func (c RefusedCall) String() string {
	kind, name := c.what()
	return fmt.Sprintf("refused the %s `%s` (HTTP %d)", kind, shorten(Printable(name)), c.HTTPStatus)
}

// Refused says what happened and what helps.
func (s Server) Refused(c RefusedCall) Words {
	kind, _ := c.what()
	w := Words{Fix: "If this " + kind + " needs an API key, save one", Command: setKey}
	if c.OffersSignIn {
		w = Words{Fix: "Sign in for this " + kind, Command: login}
	}
	w = s.words(w, "")
	w.Cause = s.Name + " " + c.String()
	return w
}
