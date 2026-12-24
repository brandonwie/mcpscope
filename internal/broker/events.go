package broker

import (
	"context"
	"errors"
	"time"
)

// Event is one message of the daemon's change stream (GET /api/v1/events).
type Event struct {
	Type       string         `json:"type"` // "hello", "change", "activity", or "offline" from `mcpscope events`
	Time       time.Time      `json:"time"`
	Revision   uint64         `json:"revision,omitempty"`
	InstanceID string         `json:"instance_id,omitempty"`
	Version    string         `json:"version,omitempty"`
	Commit     string         `json:"commit,omitempty"`
	Topics     []string       `json:"topics,omitempty"`
	Activity   *ActivityEvent `json:"activity,omitempty"`
	Error      string         `json:"error,omitempty"`
}

// DaemonInfo is the reply of GET /healthz.
type DaemonInfo struct {
	Version    string `json:"version"`
	Commit     string `json:"commit,omitempty"`
	InstanceID string `json:"instance_id"`
	Revision   uint64 `json:"revision,omitempty"`
}

// Info reads the identity and the current revision of a running daemon.
func (c *Client) Info(ctx context.Context) (*DaemonInfo, error) {
	var info DaemonInfo
	if err := c.doJSON(ctx, "GET", "/healthz", nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

// WatchEvents reads one change stream from the daemon's Unix socket and calls emit
// for each event. It returns when the stream ends; the caller decides on a retry.
func WatchEvents(ctx context.Context, socket string, emit func(Event)) error {
	return errors.New("not implemented")
}
