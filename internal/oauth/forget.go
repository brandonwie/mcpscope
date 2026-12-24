package oauth

import "maps"

// Forget deletes the sign-in of a server, also one for an address that the server had before. The
// keys of a server have IDs of their own: see DeleteHeader.
func (w *Writer) Forget(serverID string) error {
	had := len(w.s.records)
	maps.DeleteFunc(w.s.records, func(_ string, rec TokenRecord) bool { return rec.ServerID == serverID })
	if len(w.s.records) == had {
		return nil
	}
	return w.s.saveLocked()
}
