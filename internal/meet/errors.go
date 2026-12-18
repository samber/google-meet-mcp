package meet

import (
	"errors"
	"fmt"
	"math"
	"time"
)

var (
	// ErrNotFound is returned when Google answers 404 for a resource name.
	ErrNotFound = errors.New("meeting space not found")
	// ErrUpstreamAuth is returned when the user's Google grant is revoked or
	// expired; callers answer HTTP 401 instead of a tool error.
	ErrUpstreamAuth = errors.New("google authorization is no longer valid")
	// ErrInvalidArgument is returned when Google rejects a request as
	// malformed (HTTP 400), e.g. a bad page token.
	ErrInvalidArgument = errors.New("invalid argument")
	// ErrDriveAccess is returned when Google refuses a Drive call for lack of
	// permission: the user did not tick the Drive line at consent (granular
	// consent), or the file is not one Meet created for them.
	ErrDriveAccess = errors.New("google drive permission not granted")
)

// RateLimitedError reports a Google 429 or a local rate-limit refusal.
// It uses a value receiver so errors.As works with a RateLimitedError target.
type RateLimitedError struct {
	RetryAfter time.Duration
}

func (e RateLimitedError) Error() string {
	// Round up so the caller never retries before the limit actually resets.
	return fmt.Sprintf("rate limited, retry after %ds", int64(math.Ceil(e.RetryAfter.Seconds())))
}

// UpstreamStatusError reports a Meet API answer with an HTTP status that
// maps to no other error. It carries only the operation and the status, never
// Google's response body, so it is safe to show to the assistant.
type UpstreamStatusError struct {
	Op     string
	Status int
}

func (e UpstreamStatusError) Error() string {
	return fmt.Sprintf("meet %s: google returned HTTP %d", e.Op, e.Status)
}

// UnreachableError reports a Meet API call that got no answer from Google:
// a timeout, a refused or dropped connection, a DNS failure, or a token
// refresh refused because the server is stopping. Err is the network-level
// cause or google.ErrShuttingDown, never the request URL.
type UnreachableError struct {
	Op  string
	Err error
}

func (e UnreachableError) Error() string {
	return fmt.Sprintf("meet %s: google unreachable: %v", e.Op, e.Err)
}

func (e UnreachableError) Unwrap() error { return e.Err }
