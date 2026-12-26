package stdio

// NegotiateProtocol chooses the revision of the standard for an agent that asks for one. With the one of March 2025 an agent may send
// several requests in one message, and MCPScope does not read that. The four agents all ask for a later one. Whoever asks for
// this one knows no later one, so it gets the one before it, which has all that MCPScope offers.
func NegotiateProtocol(asked string) string {
	switch asked {
	case "2025-03-26":
		return "2024-11-05"
	case "2025-11-25", "2025-06-18", "2024-11-05":
		return asked
	default:
		return "2025-11-25"
	}
}
