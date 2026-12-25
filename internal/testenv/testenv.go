// Package testenv keeps a developer's settings of Git and agents, and other computers, out of tests. Import it for
// its side effect from each test package that runs git. One that starts the service also gives it Dial.
package testenv

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
)

// Commit signing in the global config would otherwise fail every fixture commit on
// a computer that has no signing key.
func init() {
	if err := os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull); err != nil {
		panic(err)
	}
	if os.Getenv("MCPSCOPE_TEST_MAIN") == "" { // else a test runs the command itself, with folders of its own
		if err := errors.Join(os.Setenv("CODEX_HOME", os.DevNull), os.Unsetenv("CLAUDE_CONFIG_DIR")); err != nil {
			panic(err)
		}
	}
	http.DefaultTransport.(*http.Transport).DialContext = Dial // for the sign-ins of the service
}

// Dial knows only the servers of the test itself. The service contacts every remote server in its
// settings, and some networks have an address for each name, also for one that nobody registered.
func Dial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if host != "127.0.0.1" && host != "localhost" {
		return nil, &net.OpError{Op: "dial", Net: network, Err: &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}}
	}
	return new(net.Dialer).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", port))
}
