package stdio

import (
	"context"
	"encoding/json"
	"errors"
)

// Cancelled returns the params of the notification with which the agent cancelled the request of ctx, or nil when it did not.
func Cancelled(ctx context.Context) map[string]json.RawMessage {
	var why *cancelled
	if !errors.As(context.Cause(ctx), &why) {
		return nil
	}
	return why.params
}
