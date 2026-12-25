package oauth

import (
	"maps"
	"slices"
)

// Has reports whether the store has a record like this.
func (s *Store) Has(like func(TokenRecord) bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadIfChangedLocked() == nil && (&Writer{s}).Has(like)
}

// Has is the same for somebody who has the lock.
func (w *Writer) Has(like func(TokenRecord) bool) bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(w.s.records)), like)
}

// Extract writes some records into a file of their own, encrypted with the key of this store. So the
// backup of one server holds nothing of the others. Without such records there is no file.
func (w *Writer) Extract(path string, like func(TokenRecord) bool) (found bool, err error) {
	part := &Store{dir: w.s.dir, away: w.s.away, keyPath: w.s.keyPath, encPath: path, records: maps.Clone(w.s.records)}
	maps.DeleteFunc(part.records, func(_ string, rec TokenRecord) bool { return !like(rec) })
	if len(part.records) == 0 {
		return false, nil
	}
	return true, part.saveLocked()
}

// Extracted reads such a file. It fails when the store has another key by now.
func (w *Writer) Extracted(path string) ([]TokenRecord, error) {
	part := &Store{keyPath: w.s.keyPath, encPath: path}
	if err := part.loadLocked(); err != nil {
		return nil, err
	}
	return slices.Collect(maps.Values(part.records)), nil
}

// Swap deletes records and adds others, all in one write: an error leaves the file as it was. A record
// that came in the meantime stays.
func (w *Writer) Swap(gone func(TokenRecord) bool, back []TokenRecord) error {
	had := len(w.s.records)
	maps.DeleteFunc(w.s.records, func(_ string, rec TokenRecord) bool { return gone(rec) })
	changed := len(w.s.records) != had
	for _, rec := range back {
		id := BindingKey(rec.ServerID, rec.UpstreamURL)
		if _, there := w.s.records[id]; !there {
			w.s.records[id], changed = rec, true
		}
	}
	if !changed {
		return nil
	}
	return w.s.saveLocked()
}
