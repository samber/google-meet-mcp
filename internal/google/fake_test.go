package google

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
	gmeet "google.golang.org/api/meet/v2"

	"github.com/samber/google-meet-mcp/internal/crypto"
	"github.com/samber/google-meet-mcp/internal/meet"
	"github.com/samber/google-meet-mcp/internal/store"
)

// Shared test fixtures; each names a value reused across several test files.
const (
	// testAccessTokenNew is the access token the fake token endpoint issues on refresh.
	testAccessTokenNew = "access-new"
	// testRefreshToken is the refresh token seeded for the test user.
	testRefreshToken = "refresh-1"
	// testSpace is the resource name of the meeting space the fake serves.
	testSpace = "spaces/s1"
	// testUserAgent is the User-Agent the test Upstream sends to Google.
	testUserAgent = "google-meet-mcp/v9.9.9-test"
	// testConference is the conference record the fake serves.
	testConference = "conferenceRecords/c1"
	// testMeetingCode is the meeting code of the fake space.
	testMeetingCode = "abc-mnop-xyz"
	// testNextToken is the page token the fake hands out for a second page.
	testNextToken = "page-2"
	// keyState is the JSON key of an artifact state.
	keyState = "state"
	// keyName is the JSON key of a resource name.
	keyName = "name"
)

// Route keys used by fakeGoogle to count and override requests.
const (
	routeGetSpace        = "getSpace"
	routeListConferences = "listConferences"
	routeGetConference   = "getConference"
	routeParticipants    = "participants"
	routeRecordings      = "recordings"
	routeTranscripts     = "transcripts"
	routeSmartNotes      = "smartNotes"
	routeEntries         = "entries"
	routeExport          = "export"
	routeToken           = "token"
	routeRevoke          = "revoke"
)

// fakeGoogle serves the Meet API, the OAuth token endpoint and the revoke
// endpoint on one httptest server.
type fakeGoogle struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	hits      map[string]int
	lastQuery map[string]string // route -> raw query of the last request
	lastBody  map[string][]byte // route -> body of the last request
	lastAuth  map[string]string // route -> Authorization header of the last request
	lastUA    map[string]string // route -> User-Agent header of the last request
	lastPath  map[string]string // route -> path of the last request

	tokenHits   atomic.Int32
	tokenDelay  time.Duration
	tokenError  string // OAuth error code returned by the token endpoint, "" for success
	newAccess   string // access token returned by refresh and code grants
	newRefresh  string // refresh token returned, "" to omit it
	revokeCode  int    // status returned by the revoke endpoint, 0 for 200
	revokedForm []string
	// exportBody is what the Drive export route answers, "" for the default.
	exportBody string
	// onToken, when set, runs before the token endpoint answers.
	onToken func()

	// override, when set, may answer a request itself and return true.
	override func(w http.ResponseWriter, r *http.Request, route string) bool
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	f := &fakeGoogle{
		t:         t,
		hits:      map[string]int{},
		lastQuery: map[string]string{},
		lastBody:  map[string][]byte{},
		lastAuth:  map[string]string{},
		lastUA:    map[string]string{},
		lastPath:  map[string]string{},
		newAccess: testAccessTokenNew,
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)

	return f
}

func (f *fakeGoogle) count(route string) int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.hits[route]
}

// userAgent returns the User-Agent header of the last request on route.
func (f *fakeGoogle) userAgent(route string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.lastUA[route]
}

func (f *fakeGoogle) last(route string) (query string, body []byte, auth, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.lastQuery[route], f.lastBody[route], f.lastAuth[route], f.lastPath[route]
}

// exactRoutes maps request paths served by a single route regardless of method.
var exactRoutes = map[string]string{
	"/token":  routeToken,
	"/revoke": routeRevoke,
}

// spacesPrefix is the path prefix of every Meet space route.
const spacesPrefix = "/v2/spaces/"

// conferencesPath is the conference records collection; driveExportRe matches
// the Drive export route of one file.
const conferencesPath = "/v2/conferenceRecords"

var driveExportRe = regexp.MustCompile(`^/drive/v3/files/[^/]+/export$`)

// conferenceSubRoutes maps the last path segment under a conference (or a
// transcript) to its route.
var conferenceSubRoutes = map[string]string{
	"participants": routeParticipants, "recordings": routeRecordings, "transcripts": routeTranscripts,
	"smartNotes": routeSmartNotes, "entries": routeEntries,
}

func route(r *http.Request) string {
	p := r.URL.Path
	if rt, ok := exactRoutes[p]; ok {
		return rt
	}

	if driveExportRe.MatchString(p) {
		return routeExport
	}

	if p == conferencesPath {
		return routeListConferences
	}

	if rest, ok := strings.CutPrefix(p, conferencesPath+"/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 1 {
			return routeGetConference
		}

		if rt, ok := conferenceSubRoutes[parts[len(parts)-1]]; ok {
			return rt
		}
	}

	if strings.HasPrefix(p, spacesPrefix) {
		return routeGetSpace
	}

	return ""
}

// record stores the request for later assertions and returns the current override.
func (f *fakeGoogle) record(rt string, r *http.Request, body []byte) func(http.ResponseWriter, *http.Request, string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.hits[rt]++
	f.lastQuery[rt] = r.URL.RawQuery
	f.lastBody[rt] = body
	f.lastAuth[rt] = r.Header.Get("Authorization")
	f.lastUA[rt] = r.Header.Get("User-Agent")
	f.lastPath[rt] = r.URL.Path

	return f.override
}

func (f *fakeGoogle) serve(w http.ResponseWriter, r *http.Request) {
	rt := route(r)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		f.t.Errorf("read body: %v", err)
	}

	override := f.record(rt, r, body)

	if override != nil && override(w, r, rt) {
		return
	}

	switch rt {
	case routeToken:
		f.serveToken(w)
	case routeRevoke:
		f.serveRevoke(w, body)
	case routeGetSpace:
		f.json(w, testSpaceBody(strings.TrimPrefix(r.URL.Path, "/v2/")))
	case routeListConferences, routeGetConference, routeParticipants, routeRecordings,
		routeTranscripts, routeSmartNotes, routeEntries, routeExport:
		f.serveMeetData(w, r, rt)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotImplemented)
	}
}

// serveMeetData answers the conference routes with fixed bodies. The list
// routes page: without a pageToken they answer a first page with a next token.
func (f *fakeGoogle) serveMeetData(w http.ResponseWriter, r *http.Request, rt string) {
	paged := r.URL.Query().Get("pageToken") == ""

	switch rt {
	case routeListConferences:
		resp := map[string]any{"conferenceRecords": []map[string]any{{
			keyName: testConference, "space": testSpace, "startTime": "2026-12-01T10:00:00Z",
		}}}
		if paged {
			resp["nextPageToken"] = testNextToken
		}

		f.json(w, resp)
	case routeGetConference:
		f.json(w, map[string]any{
			keyName: strings.TrimPrefix(r.URL.Path, "/v2/"), "space": testSpace,
			"startTime": "2026-12-01T10:00:00Z", "endTime": "2026-12-01T10:30:00Z", "expireTime": "2027-01-01T00:00:00Z",
		})
	case routeParticipants:
		f.json(w, map[string]any{"participants": []map[string]any{
			{keyName: "conferenceRecords/c1/participants/p1", "signedinUser": map[string]any{"displayName": "Alice", "user": "users/1"}, "earliestStartTime": "2026-12-01T10:00:00Z", "latestEndTime": "2026-12-01T10:30:00Z"},
			{keyName: "conferenceRecords/c1/participants/p2", "anonymousUser": map[string]any{"displayName": "Guest"}},
			{keyName: "conferenceRecords/c1/participants/p3", "phoneUser": map[string]any{"displayName": "+33 *** 12"}},
		}})
	case routeRecordings:
		f.json(w, map[string]any{"recordings": []map[string]any{{
			keyName: "conferenceRecords/c1/recordings/r1", keyState: "FILE_GENERATED",
			"driveDestination": map[string]any{"file": "rec-file", "exportUri": "https://drive.google.com/file/d/rec-file/view"},
		}}})
	case routeTranscripts:
		f.json(w, map[string]any{"transcripts": []map[string]any{{
			keyName: "conferenceRecords/c1/transcripts/t1", keyState: "FILE_GENERATED",
			"docsDestination": map[string]any{"document": "doc-file-0001", "exportUri": "https://docs.google.com/document/d/doc/view"},
		}}})
	case routeSmartNotes:
		f.json(w, map[string]any{"smartNotes": []map[string]any{{
			keyName: "conferenceRecords/c1/smartNotes/n1", keyState: "STARTED",
		}}})
	case routeEntries:
		resp := map[string]any{"transcriptEntries": []map[string]any{{
			keyName: "conferenceRecords/c1/transcripts/t1/entries/e1", "participant": "conferenceRecords/c1/participants/p1",
			"text": "Hello", "languageCode": "en-US", "startTime": "2026-12-01T10:00:01Z", "endTime": "2026-12-01T10:00:02Z",
		}}}
		if paged {
			resp["nextPageToken"] = testNextToken
		}

		f.json(w, resp)
	case routeExport:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		f.write(w, f.exportText())
	}
}

// exportText is the body of the Drive export route, replaceable per test.
func (f *fakeGoogle) exportText() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.exportBody != "" {
		return f.exportBody
	}

	return "Notes of the meeting."
}

// serveRevoke records the revoke form and answers with the configured status code.
func (f *fakeGoogle) serveRevoke(w http.ResponseWriter, body []byte) {
	f.mu.Lock()
	f.revokedForm = append(f.revokedForm, string(body))
	code := f.revokeCode
	f.mu.Unlock()

	if code == 0 {
		code = http.StatusOK
	}

	w.WriteHeader(code)
}

func (f *fakeGoogle) serveToken(w http.ResponseWriter) {
	f.tokenHits.Add(1)

	if f.tokenDelay > 0 {
		time.Sleep(f.tokenDelay)
	}

	f.mu.Lock()
	tokErr, access, refresh, hook := f.tokenError, f.newAccess, f.newRefresh, f.onToken
	f.mu.Unlock()

	if hook != nil {
		hook()
	}

	if tokErr != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		f.write(w, `{"error":"`+tokErr+`","error_description":"secret detail"}`)

		return
	}

	resp := map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 3600}
	if refresh != "" {
		resp["refresh_token"] = refresh
	}

	f.json(w, resp)
}

func (f *fakeGoogle) json(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")

	if err := json.NewEncoder(w).Encode(v); err != nil {
		f.t.Errorf("encode: %v", err)
	}
}

func (f *fakeGoogle) write(w http.ResponseWriter, s string) {
	if _, err := io.WriteString(w, s); err != nil {
		f.t.Errorf("write: %v", err)
	}
}

// testSpaceBody returns a meeting space named name.
func testSpaceBody(name string) *gmeet.Space {
	return &gmeet.Space{
		Name:        name,
		MeetingCode: testMeetingCode,
		MeetingUri:  "https://meet.google.com/abc-mnop-xyz",
		Config:      &gmeet.SpaceConfig{AccessType: "TRUSTED", EntryPointAccess: "ALL"},
	}
}

// testEnv is an Upstream wired to a fakeGoogle and a temp store holding one
// user with a valid access token.
type testEnv struct {
	up     *Upstream
	fake   *fakeGoogle
	st     *store.Store
	userID string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	return newDrainingTestEnv(t, nil)
}

// newDrainingTestEnv is newTestEnv with an Upstream that starts no token
// refresh once draining is closed.
func newDrainingTestEnv(t *testing.T, draining <-chan struct{}) *testEnv {
	t.Helper()

	ctx := context.Background()
	f := newFakeGoogle(t)

	keys, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}

	kr, err := crypto.ParseKeyring(keys)
	if err != nil {
		t.Fatalf("ParseKeyring: %v", err)
	}

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"), kr)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})

	u, err := st.UpsertUser(ctx, "sub-1", "user@example.com")
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	if err := st.SaveGoogleToken(ctx, u.ID, store.GoogleToken{
		RefreshToken: testRefreshToken, AccessToken: "access-1", Expiry: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("SaveGoogleToken: %v", err)
	}

	up := NewUpstream(UpstreamConfig{
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		RedirectURL:  "https://mcp.example.com/oauth/google/callback",
		Endpoint: oauth2.Endpoint{
			AuthURL:   f.srv.URL + "/auth",
			TokenURL:  f.srv.URL + "/token",
			AuthStyle: oauth2.AuthStyleInParams,
		},
		MeetBaseURL:  f.srv.URL + "/",
		DriveBaseURL: f.srv.URL + "/drive/v3/",
		RevokeURL:    f.srv.URL + "/revoke",
		UserAgent:    testUserAgent,
		Draining:     draining,
	}, st, f.srv.Client())

	return &testEnv{up: up, fake: f, st: st, userID: u.ID}
}

// expireToken replaces the stored token with an expired one.
func (e *testEnv) expireToken(t *testing.T) {
	t.Helper()

	if err := e.st.SaveGoogleToken(context.Background(), e.userID, store.GoogleToken{
		RefreshToken: testRefreshToken, AccessToken: "access-old", Expiry: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("SaveGoogleToken: %v", err)
	}
}

// meet returns the Meet client of the test user.
func (e *testEnv) meet(t *testing.T) meet.Meet {
	t.Helper()

	m, err := e.up.Meet(context.Background(), e.userID)
	if err != nil {
		t.Fatalf("Meet: %v", err)
	}

	return m
}
