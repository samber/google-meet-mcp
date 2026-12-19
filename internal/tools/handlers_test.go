package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/samber/google-meet-mcp/internal/limits"
	"github.com/samber/google-meet-mcp/internal/meet"
	"github.com/samber/google-meet-mcp/internal/obs"
)

const (
	// successContentBlocks is the text blocks of a successful result: the
	// serialized structured output only.
	successContentBlocks = 1

	testUserID = "user-1"
	testToken  = "good-token"
	// testMetadataURL is what the 401 header must point to.
	testMetadataURL = "https://mcp.example.com/.well-known/oauth-protected-resource"

	// testSpace is a well-formed meeting space resource name.
	testSpace = "spaces/abc123"
	// testMeetingCode is a well-formed meeting code.
	testMeetingCode = "abc-mnop-xyz"
	// testMeetingURI is the link of the fixture space.
	testMeetingURI = "https://meet.google.com/abc-mnop-xyz"
	// toolGetSpace is the MCP tool name that reads a meeting space.
	toolGetSpace = "get_meeting_spaces"
	// keyStatus is the structured-log and metric label key holding the call outcome.
	keyStatus = "status"
	// msgReconnect is what the assistant reads when the Google grant is gone.
	msgReconnect = "Google access was revoked; reconnect this connector"

	// argSpaces is the tool argument name, matching the JSON schema property name.
	argSpaces = "spaces"
)

// fakeMeet is an in-memory meet.Meet.
type fakeMeet struct {
	mu     sync.Mutex
	spaces map[string]meet.Space
	calls  []string
	// errs forces an error for a method name.
	errs map[string]error

	// Conference data, keyed as Google names it.
	conferences  []meet.ConferenceRecord
	participants map[string][]meet.Participant // by conference
	recordings   map[string][]meet.Artifact    // by conference
	transcripts  map[string][]meet.Artifact    // by conference
	smartNotes   map[string][]meet.Artifact    // by conference
	entries      map[string][]meet.TranscriptEntry
	docs         map[string]string // by Drive file id
	// lastQuery is the filter of the last ListConferences call.
	lastQuery meet.ConferenceQuery
	// exported lists the document ids ExportDocument was called with.
	exported []string
}

// newFakeMeet returns a fake that holds fakeSpace, reachable by id and, as
// Google allows, by meeting code.
func newFakeMeet() *fakeMeet {
	f := &fakeMeet{
		spaces: map[string]meet.Space{}, errs: map[string]error{},
		participants: map[string][]meet.Participant{}, recordings: map[string][]meet.Artifact{},
		transcripts: map[string][]meet.Artifact{}, smartNotes: map[string][]meet.Artifact{},
		entries: map[string][]meet.TranscriptEntry{}, docs: map[string]string{},
	}
	f.put(fakeSpace())

	return f
}

// put stores a space under its name and returns it.
func (f *fakeMeet) put(s meet.Space) meet.Space {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.spaces[s.Name] = s
	if s.MeetingCode != "" {
		f.spaces[spacePrefix+s.MeetingCode] = s
	}

	return s
}

func (f *fakeMeet) setErr(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err == nil {
		delete(f.errs, method)
		return
	}

	f.errs[method] = err
}

// callsOf is how many times method ran.
func (f *fakeMeet) callsOf(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	n := 0

	for _, c := range f.calls {
		if c == method {
			n++
		}
	}

	return n
}

// fakeSpace is the space the fake serves for testSpace.
func fakeSpace() meet.Space {
	return meet.Space{
		Name: testSpace, MeetingCode: testMeetingCode, MeetingURI: testMeetingURI,
		AccessType: "TRUSTED", EntryPointAccess: "ALL",
	}
}

func (f *fakeMeet) GetSpace(_ context.Context, name string) (meet.Space, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "GetSpace")
	err := f.errs["GetSpace"]
	f.mu.Unlock()

	if err != nil {
		return meet.Space{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	s, ok := f.spaces[name]
	if !ok {
		return meet.Space{}, meet.ErrNotFound
	}

	return s, nil
}

// fakeFactory hands out the same fakeMeet for the expected user.
type fakeFactory struct {
	meet *fakeMeet
	mu   sync.Mutex
	err  error
}

func (f *fakeFactory) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.err = err
}

func (f *fakeFactory) Meet(_ context.Context, userID string) (meet.Meet, error) {
	f.mu.Lock()
	err := f.err
	f.mu.Unlock()

	if err != nil {
		return nil, err
	}

	if userID != testUserID {
		return nil, fmt.Errorf("unexpected user %q", userID)
	}

	return f.meet, nil
}

type fakeToucher struct {
	mu      sync.Mutex
	touched []string
}

func (f *fakeToucher) ids() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.touched)
}

func (f *fakeToucher) TouchUser(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.touched = append(f.touched, id)

	return nil
}

// mcpauthUserIDKey is the TokenInfo.Extra key mcpauth's verifier writes and
// mcpauth.UserID reads; the package does not export it.
const mcpauthUserIDKey = "mcpauth.user_id"

// fakeVerifier accepts testToken only, with the user id where mcpauth.UserID reads it.
func fakeVerifier(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	if token != testToken {
		return nil, fmt.Errorf("%w: unknown token", auth.ErrInvalidToken)
	}

	return &auth.TokenInfo{
		Scopes:     []string{"meet"},
		Expiration: time.Now().Add(time.Hour),
		UserID:     testUserID,
		Extra:      map[string]any{mcpauthUserIDKey: testUserID},
	}, nil
}

type harness struct {
	t       *testing.T
	meet    *fakeMeet
	factory *fakeFactory
	toucher *fakeToucher
	srv     *httptest.Server
	session *mcp.ClientSession
	// logs and reg receive the JSON logs and the metrics of the server under test.
	logs *syncBuffer
	reg  *prometheus.Registry
}

type harnessOption func(*Deps)

func newHarness(t *testing.T, opts ...harnessOption) *harness {
	t.Helper()
	return newHarnessWrapped(t, nil, opts...)
}

// newHarnessWrapped is newHarness with wrap applied around the handler.
func newHarnessWrapped(t *testing.T, wrap func(http.Handler) http.Handler, opts ...harnessOption) *harness {
	t.Helper()
	h := &harness{t: t, meet: newFakeMeet(), toucher: &fakeToucher{}}
	h.factory = &fakeFactory{meet: h.meet}
	h.logs = &syncBuffer{}
	h.reg = prometheus.NewRegistry()

	deps := Deps{
		Logger:              slog.New(slog.NewJSONHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
		Metrics:             obs.NewMetrics(h.reg),
		Meet:                h.factory,
		Store:               h.toucher,
		Limiter:             limits.New(1000, 1000),
		Verifier:            fakeVerifier,
		ResourceMetadataURL: testMetadataURL,
		Version:             "test",
	}
	for _, o := range opts {
		o(&deps)
	}

	handler := NewHandler(deps)
	if wrap != nil {
		handler = wrap(handler)
	}

	h.srv = httptest.NewServer(handler)
	t.Cleanup(h.srv.Close)
	h.session = h.connect("")

	return h
}

// bearerTransport adds the test bearer token to every request.
type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)

	return http.DefaultTransport.RoundTrip(r)
}

func (h *harness) connect(version string) *mcp.ClientSession {
	h.t.Helper()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	transport := &mcp.StreamableClientTransport{
		Endpoint:             h.srv.URL,
		HTTPClient:           &http.Client{Transport: bearerTransport{token: testToken}},
		MaxRetries:           -1,
		DisableStandaloneSSE: true,
	}

	cs, err := client.Connect(context.Background(), transport, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		h.t.Fatalf("Connect(%q): %v", version, err)
	}

	h.t.Cleanup(func() {
		if err := cs.Close(); err != nil {
			h.t.Logf("close session: %v", err)
		}
	})

	return cs
}

// call runs a tool and returns its result; protocol errors fail the test.
func (h *harness) call(name string, args any) *mcp.CallToolResult {
	h.t.Helper()

	res, err := h.session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		h.t.Fatalf("CallTool(%s): %v", name, err)
	}

	return res
}

// ok runs a tool, requires success and decodes its structured output.
func (h *harness) ok(name string, args, out any) *mcp.CallToolResult {
	h.t.Helper()

	res := h.call(name, args)
	if res.IsError {
		h.t.Fatalf("%s: tool error %q", name, resultText(res))
	}

	requireSerializedOutput(h.t, name, res)

	if out != nil {
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			h.t.Fatalf("marshal structured content: %v", err)
		}

		if err := json.Unmarshal(raw, out); err != nil {
			h.t.Fatalf("decode %s output %s: %v", name, raw, err)
		}
	}

	return res
}

// fail runs a tool and requires a tool error with exactly want.
func (h *harness) fail(name string, args any, want string) {
	h.t.Helper()

	res := h.call(name, args)
	if !res.IsError {
		h.t.Fatalf("%s: IsError = false, want %q", name, want)
	}

	if got := resultText(res); got != want {
		h.t.Fatalf("%s: error = %q, want %q", name, got, want)
	}
}

func resultText(res *mcp.CallToolResult) string {
	var parts []string

	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}

	return strings.Join(parts, "\n")
}

// jsonText returns the text block of a successful result: the serialized
// structured output.
func jsonText(res *mcp.CallToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}

	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		return ""
	}

	return tc.Text
}

// requireSerializedOutput fails unless a successful result carries exactly one
// text block holding the JSON of its structured content, the only part of a
// result some clients hand to the model.
func requireSerializedOutput(t *testing.T, name string, res *mcp.CallToolResult) {
	t.Helper()

	if len(res.Content) != successContentBlocks {
		t.Fatalf("%s: %d content blocks, want %d", name, len(res.Content), successContentBlocks)
	}

	var fromText, fromStructured any
	if err := json.Unmarshal([]byte(jsonText(res)), &fromText); err != nil {
		t.Fatalf("%s: content JSON %q: %v", name, jsonText(res), err)
	}

	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("%s: marshal structured content: %v", name, err)
	}

	if err := json.Unmarshal(raw, &fromStructured); err != nil {
		t.Fatalf("%s: decode structured content %s: %v", name, raw, err)
	}

	if !reflect.DeepEqual(fromText, fromStructured) {
		t.Errorf("%s: content JSON %s differs from structured content %s", name, jsonText(res), raw)
	}
}

// spaceArgs is the get_meeting_spaces input for refs.
func spaceArgs(refs ...string) map[string]any { return map[string]any{argSpaces: refs} }

func TestGetSpaces_ByIDAndByCode(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var out GetSpacesOutput

	h.ok(toolGetSpace, spaceArgs(testSpace, testMeetingCode), &out)

	want := SpaceOutput{
		Name: testSpace, MeetingCode: testMeetingCode, MeetingURI: testMeetingURI,
		AccessType: "TRUSTED", EntryPointAccess: "ALL",
	}

	if len(out.Results) != 2 || out.Summary != "2 read" {
		t.Fatalf("output = %+v", out)
	}

	for i, r := range out.Results {
		if r.Index != i || r.Status != itemOK || r.Space == nil || *r.Space != want {
			t.Errorf("result %d = %+v, want %+v", i, r, want)
		}
	}
}

func TestGetSpaces_PartialFailures(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var out GetSpacesOutput

	h.ok(toolGetSpace, spaceArgs(testSpace, "spaces/missing", "nonsense", testMeetingCode), &out)

	if out.Summary != "2 read, 2 failed: item 1, 2" {
		t.Errorf("summary = %q", out.Summary)
	}

	if got := out.Results[1]; got.Status != itemError || got.Error != msgSpaceNotFound || got.Space != nil {
		t.Errorf("missing space result = %+v", got)
	}

	if got := out.Results[2]; got.Status != itemError || !strings.Contains(got.Error, spaceExample) {
		t.Errorf("malformed ref result = %+v, want an example input", got)
	}

	if n := h.meet.callsOf("GetSpace"); n != 3 {
		t.Errorf("GetSpace calls = %d, want 3 (the malformed ref never reaches Google)", n)
	}
}

func TestGetSpaces_ItemCountBounds(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	for _, refs := range [][]string{{}, make([]string, maxSpaceItems+1)} {
		res, err := h.session.CallTool(t.Context(), &mcp.CallToolParams{Name: toolGetSpace, Arguments: spaceArgs(refs...)})
		if err == nil && !res.IsError {
			t.Errorf("%d items accepted, want a refusal", len(refs))
		}
	}

	if n := h.meet.callsOf("GetSpace"); n != 0 {
		t.Errorf("GetSpace calls = %d, want 0", n)
	}
}

func TestReadTools_ContentMatchesStructuredContent(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	res := h.call(toolGetSpace, spaceArgs(testSpace))
	requireSerializedOutput(t, toolGetSpace, res)
}

func TestGetSpaces_Touch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.ok(toolGetSpace, spaceArgs(testSpace), nil)

	if got := h.toucher.ids(); !reflect.DeepEqual(got, []string{testUserID}) {
		t.Errorf("touched = %v, want [%s]", got, testUserID)
	}
}

func TestRateLimitedToolError(t *testing.T) {
	t.Parallel()

	// A rate of 6 reads per minute gives a burst of one.
	h := newHarness(t, func(d *Deps) { d.Limiter = limits.New(6, 1000) })
	h.meet.put(fakeSpace())
	h.ok(toolGetSpace, spaceArgs(testSpace), nil)

	res := h.call(toolGetSpace, spaceArgs(testSpace))
	if !res.IsError || !strings.HasPrefix(resultText(res), "rate limited, retry after ") || !strings.HasSuffix(resultText(res), "s") {
		t.Fatalf("result = %v %q", res.IsError, resultText(res))
	}

	if n := h.meet.callsOf("GetSpace"); n != 1 {
		t.Errorf("GetSpace calls = %d, want 1", n)
	}
}

func TestGoogleRateLimitedToolError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.meet.setErr("GetSpace", meet.RateLimitedError{RetryAfter: 1500 * time.Millisecond})
	h.fail(toolGetSpace, spaceArgs(testSpace), "rate limited, retry after 2s")
}

func TestUpstreamAuthMessage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.factory.setErr(meet.ErrUpstreamAuth)
	h.fail(toolGetSpace, spaceArgs(testSpace), msgReconnect)
	h.factory.setErr(nil)
	h.meet.setErr("GetSpace", fmt.Errorf("meet get space: %w", meet.ErrUpstreamAuth))
	h.fail(toolGetSpace, spaceArgs(testSpace), msgReconnect)
}

func TestToolErrorsHideUnknownCauses(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	// An upstream status belongs to its item: the status and operation only.
	h.meet.setErr("GetSpace", meet.UpstreamStatusError{Op: "get space", Status: 503})

	var out GetSpacesOutput

	h.ok(toolGetSpace, spaceArgs(testSpace), &out)

	if got := out.Results[0]; got.Status != itemError || got.Error != "meet get space: google returned HTTP 503" {
		t.Errorf("result = %+v", got)
	}

	h.meet.setErr("GetSpace", errors.New("dial tcp 10.0.0.1:443: connection refused"))
	h.fail(toolGetSpace, spaceArgs(testSpace), msgInternal)
}

func TestInvalidArgumentMessage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.meet.setErr("GetSpace", fmt.Errorf("meet get space: %w", meet.ErrInvalidArgument))

	var out GetSpacesOutput

	h.ok(toolGetSpace, spaceArgs(testSpace), &out)

	if got := out.Results[0]; got.Status != itemError || got.Error != msgInvalidArgument {
		t.Errorf("result = %+v", got)
	}
}

func TestSpaceName(t *testing.T) {
	t.Parallel()

	good := map[string]string{
		testSpace:       testSpace,
		testMeetingCode: "spaces/" + testMeetingCode,
		"spaces/a_b-C9": "spaces/a_b-C9",
	}
	for in, want := range good {
		got, err := spaceName(in)
		if err != nil || got != want {
			t.Errorf("spaceName(%q) = %q, %v; want %q", in, got, err, want)
		}
	}

	for _, bad := range []string{
		"", "spaces/", "spaces/../x", "spaces/a/b", "spaces/a?x=1", "conferenceRecords/c1", "files/c1",
		"abc-mnop", "ABC-MNOP-XYZ", "abc-mnop-xyz/", " spaces/abc",
	} {
		if _, err := spaceName(bad); err == nil {
			t.Errorf("spaceName(%q) = nil error, want a refusal", bad)
		}
	}
}

func TestSpace_RejectedBeforeGoogle(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	for _, bad := range []string{"spaces/../x", "files/c1", "x"} {
		var out GetSpacesOutput

		h.ok(toolGetSpace, spaceArgs(bad), &out)

		if got := out.Results[0]; got.Status != itemError || !strings.Contains(got.Error, spaceExample) {
			t.Errorf("space %q: result = %+v, want a refusal naming %q", bad, got, spaceExample)
		}
	}

	if n := h.meet.callsOf("GetSpace"); n != 0 {
		t.Errorf("GetSpace calls = %d, want 0", n)
	}
}

// TestRunTool_WriteChargesWriteBucket checks the write path of the middleware
// with no write tool registered yet: a write call spends the write bucket and
// takes the write lock, reads keep their own bucket.
func TestRunTool_WriteChargesWriteBucket(t *testing.T) {
	t.Parallel()

	deps := Deps{Meet: &fakeFactory{meet: newFakeMeet()}, Store: &fakeToucher{}, Limiter: limits.New(1000, 6)}
	body := func(context.Context, meet.Meet, GetSpacesInput) (GetSpacesOutput, error) {
		return GetSpacesOutput{}, nil
	}

	if _, _, err := runTool(t.Context(), deps, testUserID, true, body, GetSpacesInput{}); err != nil {
		t.Fatalf("first write: %v", err)
	}

	_, _, err := runTool(t.Context(), deps, testUserID, true, body, GetSpacesInput{})
	if err == nil || !strings.HasPrefix(err.Error(), msgRateLimitedPrefix) {
		t.Fatalf("second write err = %v, want rate limited", err)
	}

	if _, _, err := runTool(t.Context(), deps, testUserID, false, body, GetSpacesInput{}); err != nil {
		t.Errorf("read after the write budget is spent: %v", err)
	}
}

func TestToolAnnotations(t *testing.T) {
	t.Parallel()

	srv := NewServer(Deps{Meet: &fakeFactory{meet: newFakeMeet()}, Store: &fakeToucher{}, Limiter: limits.New(10, 10), Version: "test"})
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()

	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}

	t.Cleanup(func() {
		if err := ss.Close(); err != nil {
			t.Logf("close: %v", err)
		}
	})

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}

	t.Cleanup(func() {
		if err := cs.Close(); err != nil {
			t.Logf("close: %v", err)
		}
	})

	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}

	reads := allToolNames

	got := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		got[tool.Name] = tool
	}

	if len(got) != len(reads) {
		t.Errorf("tools = %d, want %d", len(got), len(reads))
	}

	checkReadAnnotations(t, got, reads)

	for name, tool := range got {
		if tool.OutputSchema == nil {
			t.Errorf("%s: no output schema", name)
		}

		checkDirectoryMetadata(t, name, tool)
	}
}

// checkDirectoryMetadata requires what both directories reject tools without:
// Claude's wants a title, OpenAI's wants every hint set explicitly.
func checkDirectoryMetadata(t *testing.T, name string, tool *mcp.Tool) {
	t.Helper()

	if tool.Title == "" || tool.Annotations == nil || tool.Annotations.Title != tool.Title {
		t.Errorf("%s: want title on the tool and in its annotations", name)
	}

	if tool.Annotations == nil || tool.Annotations.DestructiveHint == nil ||
		tool.Annotations.OpenWorldHint == nil || *tool.Annotations.OpenWorldHint {
		t.Errorf("%s: want explicit destructiveHint and openWorldHint false", name)
	}
}

// checkReadAnnotations requires the read-only hint on every named tool.
func checkReadAnnotations(t *testing.T, got map[string]*mcp.Tool, names []string) {
	t.Helper()

	for _, name := range names {
		tool := got[name]
		if tool == nil || tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s: want readOnlyHint", name)
		}
	}
}
