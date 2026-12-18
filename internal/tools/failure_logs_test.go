package tools

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/samber/google-meet-mcp/internal/meet"
)

// Log level names as the JSON handler writes them.
const (
	levelNameInfo  = "INFO"
	levelNameWarn  = "WARN"
	levelNameError = "ERROR"
)

// opGetSpace is the Meet operation the status error names.
const opGetSpace = "get space"

// Every failed call says why in its log line: before, only an internal error or
// an unreachable Google was classified, so a Google 5xx logged one info line.
func TestFailureLogs_EveryFailureHasAClass(t *testing.T) {
	t.Parallel()

	status := meet.UpstreamStatusError{Op: opGetSpace, Status: 503}

	cases := []struct {
		name  string
		err   error
		want  string
		class string
		level string
	}{
		{"google status", status, status.Error(), errorClassUpstreamStatus, levelNameWarn},
		{"not found", meet.ErrNotFound, msgSpaceNotFound, errorClassNotFound, levelNameInfo},
		{"invalid argument", fmt.Errorf("meet: %w", meet.ErrInvalidArgument), msgInvalidArgument, errorClassInvalidArgument, levelNameInfo},
		{"upstream auth", meet.ErrUpstreamAuth, msgUpstreamAuth, errorClassUpstreamAuth, levelNameInfo},
		{"internal", errors.New("boom"), msgInternal, errorClassInternal, levelNameError},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h, buf := logHarness(t, slog.LevelInfo)
			h.meet.setErr("GetSpace", tc.err)

			// A one-space call: the failure of the item is the call's own.
			if tc.class == errorClassUpstreamStatus || tc.class == errorClassNotFound || tc.class == errorClassInvalidArgument {
				var out GetSpacesOutput

				h.ok(toolGetSpace, spaceArgs(testSpace), &out)

				lines := buf.lines(t, msgItemFailureLog)
				if tc.class == errorClassNotFound {
					if len(lines) != 0 {
						t.Errorf("a missing space is logged: %v", lines)
					}

					return
				}

				if len(lines) != 1 || lines[0][keyErrorClass] != tc.class || lines[0]["level"] != tc.level {
					t.Errorf("item failure lines = %v, want one %q at %s", lines, tc.class, tc.level)
				}

				return
			}

			h.fail(toolGetSpace, spaceArgs(testSpace), tc.want)

			rec := toolLine(t, buf, toolGetSpace)
			if rec[keyErrorClass] != tc.class || rec["level"] != tc.level || rec[keyStatus] != statusError {
				t.Errorf("line = %v, want class %q at %s", rec, tc.class, tc.level)
			}
		})
	}
}

// A failed batch item is logged with its index and class, whatever the cause;
// only a missing resource is left out, as a normal outcome the answer shows.
func TestFailureLogs_BatchItemsAreLogged(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	h.meet.setErr("GetConference", meet.UpstreamStatusError{Op: "get conference", Status: 500})

	var out ConferencesOutput

	h.ok("get_conferences", map[string]any{argConferences: []string{testConference, "bad"}}, &out)

	lines := buf.lines(t, msgItemFailureLog)
	if len(lines) != 2 {
		t.Fatalf("item failure lines = %v, want 2 (a failed read and a refused input)", lines)
	}

	byItem := map[float64]map[string]any{}

	for _, l := range lines {
		index, _ := l["item"].(float64)
		byItem[index] = l
	}

	if got := byItem[0]; got[keyErrorClass] != errorClassUpstreamStatus || got["level"] != levelNameWarn || got["tool"] != toolGetConferences {
		t.Errorf("item 0 line = %v", got)
	}

	if got := byItem[1]; got[keyErrorClass] != errorClassClient || got["level"] != levelNameInfo {
		t.Errorf("item 1 line = %v", got)
	}
}

// A part of a conference that cannot be read becomes a warning in the answer
// and a line in the log.
func TestFailureLogs_FailedPartIsLogged(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	seedMeeting(h.meet, 1)
	h.meet.setErr("ListParticipants", meet.UpstreamStatusError{Op: "list participants", Status: 500})

	var out ConferencesOutput

	h.ok("get_conferences", map[string]any{argConferences: []string{testConference}}, &out)

	lines := buf.lines(t, msgItemFailureLog)
	if len(lines) != 1 || lines[0][keyErrorClass] != errorClassUpstreamStatus {
		t.Errorf("item failure lines = %v, want one upstream_status", lines)
	}
}

// The log carries labels, never the text of an error or an argument.
func TestFailureLogs_NeverQuoteErrorText(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	h.meet.setErr("GetSpace", meet.UpstreamStatusError{Op: "get space " + fakeSecretName, Status: 500})

	var out GetSpacesOutput

	h.ok(toolGetSpace, spaceArgs(fakeSecretSpace), &out)

	if strings.Contains(buf.String(), fakeSecretName) || strings.Contains(buf.String(), fakeSecretSpace) {
		t.Errorf("logs quote an error text or an argument:\n%s", buf.String())
	}
}
