package invite

import "errors"

// Stable time and replay categories let local APIs and user interfaces explain
// why a signed invitation was rejected without weakening its validation.
var (
	ErrClockUncertain = errors.New("local clock is uncertain")
	ErrIssuedInFuture = errors.New("signed message was issued in the future")
	ErrInviteExpired  = errors.New("invite expired")
	ErrSessionExpired = errors.New("interactive session expired")
	ErrCandidateStale = errors.New("candidate is stale")
	ErrReplayDetected = errors.New("replay detected")
)

func IsTemporalError(err error) bool {
	return errors.Is(err, ErrClockUncertain) || errors.Is(err, ErrIssuedInFuture) ||
		errors.Is(err, ErrInviteExpired) || errors.Is(err, ErrSessionExpired) ||
		errors.Is(err, ErrCandidateStale)
}
