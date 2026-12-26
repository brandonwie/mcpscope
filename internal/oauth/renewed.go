package oauth

import (
	"context"
	"errors"
	"slices"
	"time"
)

// renewedSignIn has the new tokens of a sign-in while they are not in the file.
type renewedSignIn struct {
	rec  TokenRecord
	over string // the refresh token that the file still has
}

// renewedLimit is short, because an agent waits for its answer meanwhile.
const renewedLimit = 500 * time.Millisecond

// replace puts rec in the place of the sign-in that has this refresh token. Without that sign-in it
// changes nothing. The server may not accept the old tokens any more. So when the file cannot be
// written now, the new ones stay in memory, where Get finds them, until SaveRenewed can write them.
func (s *Store) replace(refreshToken string, rec TokenRecord) error {
	rec.SignedInAt, rec.UpdatedAt = rec.Since(), time.Now().UTC()
	key := BindingKey(rec.ServerID, rec.UpstreamURL)
	err := s.write(context.Background(), renewedLimit, func(*Writer) error {
		if s.records[key].RefreshToken != refreshToken {
			return ErrAccountChanged
		}
		s.records[key] = rec
		return s.saveLocked()
	})
	if err == nil || errors.Is(err, ErrAccountChanged) {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reloadIfChangedLocked() == nil && s.records[key].RefreshToken != refreshToken {
		return ErrAccountChanged
	}
	if before, ok := s.renewed[key]; ok {
		refreshToken = before.over
	}
	s.renewed[key] = renewedSignIn{rec, refreshToken}
	s.file = nil // the next look finds it
	return nil
}

// addRenewedLocked forgets a renewed sign-in when the file does not have the one before it any more:
// somebody signed out or in again.
func (s *Store) addRenewedLocked() {
	for key, r := range s.renewed {
		if s.records[key].RefreshToken == r.over {
			s.records[key] = r.rec
		} else {
			delete(s.renewed, key)
		}
	}
}

// Unsaved reports whether a renewed sign-in is only in memory.
func (s *Store) Unsaved() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.renewed) > 0
}

// SaveRenewed tries once to write the renewed sign-ins that are only in memory. It names their
// servers, also when it fails.
func (s *Store) SaveRenewed() (servers []string, err error) {
	s.mu.Lock()
	_ = s.reloadIfChangedLocked() // somebody may have signed out or in again
	for _, r := range s.renewed {
		servers = append(servers, r.rec.ServerID)
	}
	s.mu.Unlock()
	if len(servers) == 0 {
		return nil, nil
	}
	slices.Sort(servers)
	return servers, s.write(context.Background(), 0, func(*Writer) error { return s.saveLocked() })
}
