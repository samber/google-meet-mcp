package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/samber/google-meet-mcp/internal/limits"
	"github.com/samber/google-meet-mcp/internal/meet"
	"github.com/samber/google-meet-mcp/internal/obs"
)

const (
	// fakeSecretName is personal data that must never reach an info log.
	fakeSecretName = "https://meet.google.com/zzz-secret-code" //nolint:gosec // G101: a test marker, not a credential
	// fakeSecretSpace is a tool argument that must never reach an info log.
	fakeSecretSpace = "spaces/secret-space-id"
	// fakeGoogleStatus is the status the fake Meet client reports.
	fakeGoogleStatus = 203
)

// syncBuffer is a goroutine-safe log sink: the MCP handler logs from server
// goroutines while the test reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

// lines decodes every JSON log record whose msg is msg.
func (b *syncBuffer) lines(t *testing.T, msg string) []map[string]any {
	t.Helper()

	var out []map[string]any

	for raw := range strings.SplitSeq(strings.TrimSpace(b.String()), "\n") {
		if raw == "" {
			continue
		}

		var rec map[string]any
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			t.Fatalf("log line %q is not JSON: %v", raw, err)
		}

		if rec["msg"] == msg {
			out = append(out, rec)
		}
	}

	return out
}

// statusMeet reports a Google status on every GetSpace, as the Meet client's
// hook does in production.
type statusMeet struct {
	*fakeMeet
}

func (s statusMeet) GetSpace(ctx context.Context, name string) (meet.Space, error) {
	obs.RecordGoogleStatus(ctx, fakeGoogleStatus)
	return s.fakeMeet.GetSpace(ctx, name)
}

type statusFactory struct{ meet statusMeet }

func (f statusFactory) Meet(context.Context, string) (meet.Meet, error) { return f.meet, nil }

// logHarness builds a harness logging JSON at level into the returned buffer.
func logHarness(t *testing.T, level slog.Level, opts ...harnessOption) (*harness, *syncBuffer) {
	t.Helper()

	buf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: level}))

	opts = append([]harnessOption{func(d *Deps) {
		d.Logger = logger

		base, ok := d.Meet.(*fakeFactory)
		if !ok {
			t.Fatalf("default meet factory is %T, want *fakeFactory", d.Meet)
		}

		d.Meet = statusFactory{meet: statusMeet{fakeMeet: base.meet}}
	}}, opts...)

	return newHarness(t, opts...), buf
}

func toolLine(t *testing.T, buf *syncBuffer, tool string) map[string]any {
	t.Helper()

	for _, rec := range buf.lines(t, "tool call") {
		if rec["tool"] == tool {
			return rec
		}
	}

	t.Fatalf("no tool call line for %s in:\n%s", tool, buf.String())

	return nil
}

func TestToolLog_InfoHasNoPayload(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	s := fakeSpace()
	s.MeetingURI = fakeSecretName
	h.meet.put(s)
	h.ok(toolGetSpace, spaceArgs(testSpace), nil)

	rec := toolLine(t, buf, toolGetSpace)
	if rec["level"] != "INFO" {
		t.Errorf("level = %v, want INFO", rec["level"])
	}

	for _, key := range []string{"args", "result"} {
		if _, ok := rec[key]; ok {
			t.Errorf("info line has %q", key)
		}
	}

	want := map[string]any{
		"user_id":       testUserID,
		keyStatus:       "ok",
		"google_status": float64(fakeGoogleStatus),
		"result_count":  float64(1),
	}
	for k, v := range want {
		if rec[k] != v {
			t.Errorf("%s = %v, want %v", k, rec[k], v)
		}
	}

	if _, ok := rec["duration_ms"].(float64); !ok {
		t.Errorf("duration_ms = %v, want a number", rec["duration_ms"])
	}

	if strings.Contains(buf.String(), fakeSecretName) {
		t.Errorf("info logs contain the meeting link:\n%s", buf.String())
	}
}

func TestToolLog_DebugHasPayload(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelDebug)
	s := fakeSpace()
	s.MeetingURI = fakeSecretName
	h.meet.put(s)
	h.ok(toolGetSpace, spaceArgs(testSpace), nil)

	rec := toolLine(t, buf, toolGetSpace)

	args, ok := rec["args"].(map[string]any)
	if !ok || !reflect.DeepEqual(args[argSpaces], []any{testSpace}) {
		t.Errorf("args = %v, want space %s", rec["args"], testSpace)
	}

	result, err := json.Marshal(rec["result"])
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}

	if !strings.Contains(string(result), fakeSecretName) {
		t.Errorf("result = %s, want the meeting link", result)
	}
}

// metricValue returns the counter value of the first series of the named
// family whose labels match, or 0 when none does.
func metricValue(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) float64 {
	t.Helper()

	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("Gather: %v", err)
	}

	for _, f := range families {
		if f.GetName() != name {
			continue
		}

	next:
		for _, metric := range f.GetMetric() {
			for _, l := range metric.GetLabel() {
				if labels[l.GetName()] != l.GetValue() {
					continue next
				}
			}

			return metric.GetCounter().GetValue()
		}
	}

	return 0
}

func TestToolLog_RateLimitedAndMetrics(t *testing.T) {
	t.Parallel()

	reg := prometheus.NewRegistry()
	m := obs.NewMetrics(reg)
	// A rate of 12 reads per minute gives a burst of two.
	h, buf := logHarness(t, slog.LevelInfo, func(d *Deps) {
		d.Limiter = limits.New(12, 1000)
		d.Metrics = m
	})
	h.meet.put(fakeSpace())
	h.ok(toolGetSpace, spaceArgs(testSpace), nil)

	// Google's own 429 is counted apart from the local buckets.
	h.meet.setErr("GetSpace", meet.RateLimitedError{RetryAfter: time.Second})
	h.fail(toolGetSpace, spaceArgs(testSpace), "rate limited, retry after 1s")

	res := h.call(toolGetSpace, spaceArgs(testSpace))
	if !res.IsError {
		t.Fatal("third read was not rate limited")
	}

	statuses := map[string]int{}

	for _, rec := range buf.lines(t, "tool call") {
		if rec["tool"] == toolGetSpace {
			status, ok := rec[keyStatus].(string)
			if !ok {
				t.Fatalf("status = %v, want a string", rec[keyStatus])
			}

			statuses[status]++
		}
	}

	if statuses["ok"] != 1 || statuses["rate_limited"] != 2 {
		t.Errorf("get_meeting_space statuses = %v, want one ok and two rate_limited", statuses)
	}

	checks := []struct {
		name   string
		labels map[string]string
		want   float64
	}{
		{"google_meet_mcp_tool_calls_total", map[string]string{"tool": toolGetSpace, keyStatus: "ok"}, 1},
		{"google_meet_mcp_tool_calls_total", map[string]string{"tool": toolGetSpace, keyStatus: "rate_limited"}, 2},
		{"google_meet_mcp_rate_limited_total", map[string]string{argKind: "read"}, 1},
		{"google_meet_mcp_rate_limited_total", map[string]string{argKind: "google"}, 1},
	}
	for _, c := range checks {
		if got := metricValue(t, reg, c.name, c.labels); got != c.want {
			t.Errorf("%s%v = %v, want %v", c.name, c.labels, got, c.want)
		}
	}

	if n := testutil.CollectAndCount(reg, "google_meet_mcp_tool_call_duration_seconds"); n == 0 {
		t.Error("no tool latency histogram")
	}
}

func TestMapError_InternalErrorHidesCause(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	cause := errors.New("meet get space: dial tcp 10.0.0.1:443: connection refused")
	h.meet.setErr("GetSpace", cause)
	h.fail(toolGetSpace, spaceArgs(fakeSecretSpace), msgInternal)

	if rec := toolLine(t, buf, toolGetSpace); rec[keyStatus] != "error" {
		t.Errorf("status = %v, want error", rec[keyStatus])
	}

	failed := buf.lines(t, "tool call failed")
	if len(failed) != 1 {
		t.Fatalf("tool call failed lines = %d, want 1:\n%s", len(failed), buf.String())
	}

	if failed[0]["level"] != "ERROR" || failed[0]["error"] != cause.Error() || failed[0]["tool"] != toolGetSpace {
		t.Errorf("failure line = %v, want ERROR with the cause", failed[0])
	}

	if strings.Contains(buf.String(), fakeSecretSpace) {
		t.Errorf("logs contain the tool argument:\n%s", buf.String())
	}
}

func TestMapError_KnownErrorsPassThrough(t *testing.T) {
	t.Parallel()

	cases := []struct {
		err  error
		want string
	}{
		{meet.UpstreamStatusError{Op: "get space", Status: 503}, "meet get space: google returned HTTP 503"},
		{meet.RateLimitedError{RetryAfter: time.Second}, "rate limited, retry after 1s"},
		{meet.ErrNotFound, msgSpaceNotFound},
		{errors.New("boom"), msgInternal},
	}
	for _, c := range cases {
		got := mapError(c.err, msgSpaceNotFound)
		if got.Error() != c.want {
			t.Errorf("mapError(%v) = %q, want %q", c.err, got.Error(), c.want)
		}
	}
}

func TestToolLog_GoogleUnreachable(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	cause := meet.UnreachableError{Op: "get space", Err: errors.New("dial tcp 142.250.0.1:443: connect: connection refused")}
	h.meet.setErr("GetSpace", cause)
	h.fail(toolGetSpace, spaceArgs(fakeSecretSpace), msgUnreachable)

	if rec := toolLine(t, buf, toolGetSpace); rec[keyStatus] != "error" {
		t.Errorf("status = %v, want error", rec[keyStatus])
	}

	failed := buf.lines(t, "tool call failed")
	if len(failed) != 1 || failed[0]["level"] != "WARN" || failed[0]["error"] != cause.Error() {
		t.Fatalf("tool call failed lines = %v, want one WARN line with the cause", failed)
	}

	if strings.Contains(buf.String(), fakeSecretSpace) || strings.Contains(buf.String(), "https://") {
		t.Errorf("logs contain the query or a URL:\n%s", buf.String())
	}
}

func TestToolCallCanceledIsInfo(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelInfo)
	h.meet.setErr("GetSpace", fmt.Errorf("meet get space: %w", context.Canceled))
	h.fail(toolGetSpace, spaceArgs(fakeSecretSpace), msgCanceled)

	rec := toolLine(t, buf, toolGetSpace)
	if rec[keyStatus] != statusCanceled || rec["level"] != "INFO" {
		t.Errorf("line = %v, want INFO with status canceled", rec)
	}

	if rec[keyErrorClass] != errorClassCanceled {
		t.Errorf("error_class = %v, want %q", rec[keyErrorClass], errorClassCanceled)
	}

	if got := mapError(context.Canceled, msgSpaceNotFound).Error(); got != msgCanceled {
		t.Errorf("context.Canceled = %q", got)
	}

	if failed := buf.lines(t, "tool call failed"); len(failed) != 0 {
		t.Errorf("canceled call logged as a failure: %v", failed)
	}

	if strings.Contains(buf.String(), `"level":"ERROR"`) {
		t.Errorf("canceled call logged at error:\n%s", buf.String())
	}
}
