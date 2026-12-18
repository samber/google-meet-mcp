package google

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/samber/google-meet-mcp/internal/meet"
)

func TestGetSpace_MapsFields(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	got, err := env.meet(t).GetSpace(context.Background(), testSpace)
	if err != nil {
		t.Fatalf("GetSpace: %v", err)
	}

	want := meet.Space{
		Name: testSpace, MeetingCode: testMeetingCode, MeetingURI: "https://meet.google.com/abc-mnop-xyz",
		AccessType: "TRUSTED", EntryPointAccess: "ALL",
	}
	if got != want {
		t.Errorf("space = %+v, want %+v", got, want)
	}
}

func TestGetSpace_ErrorMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		status int
		check  func(error) bool
	}{
		{"not found", http.StatusNotFound, func(err error) bool { return errors.Is(err, meet.ErrNotFound) }},
		{"bad request", http.StatusBadRequest, func(err error) bool { return errors.Is(err, meet.ErrInvalidArgument) }},
		{"rate limited", http.StatusTooManyRequests, func(err error) bool {
			var rl meet.RateLimitedError

			return errors.As(err, &rl) && rl.RetryAfter == 7*time.Second
		}},
		{"other status", http.StatusForbidden, func(err error) bool {
			var us meet.UpstreamStatusError

			return errors.As(err, &us) && us.Status == http.StatusForbidden && us.Op == opGetSpace
		}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := newTestEnv(t)
			env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
				if rt != routeGetSpace {
					return false
				}

				w.Header().Set("Retry-After", "7")
				w.WriteHeader(tc.status)

				return true
			}

			_, err := env.meet(t).GetSpace(context.Background(), testSpace)
			if !tc.check(err) {
				t.Errorf("GetSpace err = %v", err)
			}
		})
	}
}

func TestGetSpace_RetriesOnceOn5xx(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
		if rt != routeGetSpace || env.fake.count(routeGetSpace) > 1 {
			return false
		}

		w.WriteHeader(http.StatusServiceUnavailable)

		return true
	}

	if _, err := env.meet(t).GetSpace(context.Background(), testSpace); err != nil {
		t.Fatalf("GetSpace: %v", err)
	}

	if n := env.fake.count(routeGetSpace); n != 2 {
		t.Errorf("get space calls = %d, want 2", n)
	}
}
