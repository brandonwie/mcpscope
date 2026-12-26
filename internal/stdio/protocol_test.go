package stdio

import "testing"

// Only the revision of March 2025 has several requests in one message, and MCPScope does not read that. An agent that asks for
// this revision gets the one before it, which it knows too, and none of the four agents asks for it.
func TestARevisionWithSeveralRequestsInOne(t *testing.T) {
	for asked, want := range map[string]string{
		"2024-11-05": "2024-11-05", "2025-03-26": "2024-11-05", "2025-06-18": "2025-06-18", "2025-11-25": "2025-11-25", "2026-07-28": "2025-11-25", "": "2025-11-25",
	} {
		if got := NegotiateProtocol(asked); got != want {
			t.Errorf("an agent that asks for %q gets %q", asked, got)
		}
	}
}
