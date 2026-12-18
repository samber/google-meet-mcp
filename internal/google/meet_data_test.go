package google

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/samber/google-meet-mcp/internal/meet"
)

func TestConferenceFilter(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		q    meet.ConferenceQuery
		want string
	}{
		{"empty", meet.ConferenceQuery{}, ""},
		{"space name", meet.ConferenceQuery{Space: "spaces/abc_1-X"}, `space.name = "spaces/abc_1-X"`},
		{"meeting code", meet.ConferenceQuery{Space: testMeetingCode}, `space.meeting_code = "abc-mnop-xyz"`},
		{
			"times in UTC",
			meet.ConferenceQuery{From: "2026-12-01T11:00:00+01:00", To: "2026-12-02T00:00:00Z"},
			`start_time>="2026-12-01T10:00:00.000Z" AND start_time<="2026-12-02T00:00:00.000Z"`,
		},
		{"ongoing", meet.ConferenceQuery{Ongoing: true}, "end_time IS NULL"},
		{
			"all",
			meet.ConferenceQuery{Space: testMeetingCode, From: "2026-12-01T00:00:00Z", Ongoing: true},
			`space.meeting_code = "abc-mnop-xyz" AND start_time>="2026-12-01T00:00:00.000Z" AND end_time IS NULL`,
		},
	}
	for _, tc := range tests {
		got, err := conferenceFilter(tc.q)
		if err != nil || got != tc.want {
			t.Errorf("%s: filter = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}

	for _, bad := range []meet.ConferenceQuery{
		{Space: `spaces/a" OR space.name = "spaces/b`},
		{Space: "spaces/a b"},
		{Space: "ABC-MNOP-XYZ"},
		{Space: testConference},
		{From: `2026-12-01T00:00:00Z" OR 1=1`},
		{To: "tomorrow"},
	} {
		if got, err := conferenceFilter(bad); !errors.Is(err, meet.ErrInvalidArgument) || got != "" {
			t.Errorf("filter(%+v) = %q, %v; want ErrInvalidArgument", bad, got, err)
		}
	}
}

func TestListConferences_SendsFilterAndPages(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	page, err := env.meet(t).ListConferences(context.Background(),
		meet.ConferenceQuery{Space: testMeetingCode, Ongoing: true}, meet.PageRequest{Limit: 7, Cursor: "tok_1"})
	if err != nil {
		t.Fatalf("ListConferences: %v", err)
	}

	if len(page.Items) != 1 || page.Items[0].Name != testConference || page.Items[0].Space != testSpace || page.Next != "" {
		t.Errorf("page = %+v", page)
	}

	raw, _, _, _ := env.fake.last(routeListConferences)

	q, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatalf("query %q: %v", raw, err)
	}

	if q.Get("filter") != `space.meeting_code = "abc-mnop-xyz" AND end_time IS NULL` || q.Get("pageSize") != "7" || q.Get("pageToken") != "tok_1" {
		t.Errorf("query = %v", q)
	}

	first, err := env.meet(t).ListConferences(context.Background(), meet.ConferenceQuery{}, meet.PageRequest{Limit: 10})
	if err != nil || first.Next != testNextToken {
		t.Errorf("first page next = %q, %v; want page-2", first.Next, err)
	}

	if raw, _, _, _ := env.fake.last(routeListConferences); strings.Contains(raw, "filter") {
		t.Errorf("an empty query sent a filter: %q", raw)
	}
}

func TestListConferences_BadFilterSendsNothing(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	_, err := env.meet(t).ListConferences(context.Background(), meet.ConferenceQuery{Space: `x" OR "1`}, meet.PageRequest{Limit: 5})
	if !errors.Is(err, meet.ErrInvalidArgument) {
		t.Errorf("err = %v, want ErrInvalidArgument", err)
	}

	if n := env.fake.count(routeListConferences); n != 0 {
		t.Errorf("requests = %d, want 0", n)
	}
}

func TestMeetData_MapsConference(t *testing.T) {
	t.Parallel()

	m := newTestEnv(t).meet(t)

	conf, err := m.GetConference(context.Background(), testConference)
	if err != nil || conf.Name != testConference || conf.EndTime != "2026-12-01T10:30:00Z" || conf.ExpireTime == "" {
		t.Errorf("conference = %+v, %v", conf, err)
	}
}

func TestMeetData_MapsParticipants(t *testing.T) {
	t.Parallel()

	m := newTestEnv(t).meet(t)

	parts, err := m.ListParticipants(context.Background(), testConference, meet.PageRequest{Limit: 100})
	if err != nil || len(parts.Items) != 3 {
		t.Fatalf("participants = %+v, %v", parts, err)
	}

	kinds := []string{parts.Items[0].Kind, parts.Items[1].Kind, parts.Items[2].Kind}
	if kinds[0] != meet.ParticipantSignedIn || kinds[1] != meet.ParticipantAnonymous || kinds[2] != meet.ParticipantPhone {
		t.Errorf("kinds = %v", kinds)
	}

	if parts.Items[0].DisplayName != "Alice" || parts.Items[0].FirstJoin == "" {
		t.Errorf("participant 0 = %+v", parts.Items[0])
	}
}

func TestMeetData_MapsArtifacts(t *testing.T) {
	t.Parallel()

	m := newTestEnv(t).meet(t)
	ctx := context.Background()

	rec, err := m.ListRecordings(ctx, testConference)
	if err != nil || len(rec) != 1 || rec[0].FileID != "rec-file" || rec[0].ViewURL == "" {
		t.Errorf("recordings = %+v, %v", rec, err)
	}

	tr, err := m.ListTranscripts(ctx, testConference)
	if err != nil || len(tr) != 1 || tr[0].FileID != "doc-file-0001" || tr[0].State != "FILE_GENERATED" {
		t.Errorf("transcripts = %+v, %v", tr, err)
	}

	notes, err := m.ListSmartNotes(ctx, testConference)
	if err != nil || len(notes) != 1 || notes[0].FileID != "" || notes[0].State != "STARTED" {
		t.Errorf("smart notes = %+v, %v (no destination until generated)", notes, err)
	}
}

func TestMeetData_MapsTranscriptEntries(t *testing.T) {
	t.Parallel()

	m := newTestEnv(t).meet(t)

	entries, err := m.ListTranscriptEntries(context.Background(), "conferenceRecords/c1/transcripts/t1", meet.PageRequest{Limit: 100})
	if err != nil || len(entries.Items) != 1 || entries.Next != testNextToken {
		t.Fatalf("entries = %+v, %v", entries, err)
	}

	if e := entries.Items[0]; e.Text != "Hello" || e.Language != "en-US" || e.Participant != "conferenceRecords/c1/participants/p1" {
		t.Errorf("entry = %+v", e)
	}
}

func TestMeetData_UsesTheUsersToken(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	if _, err := env.meet(t).ListTranscriptEntries(context.Background(), "conferenceRecords/c1/transcripts/t1", meet.PageRequest{Limit: 5}); err != nil {
		t.Fatalf("ListTranscriptEntries: %v", err)
	}

	_, _, auth, _ := env.fake.last(routeEntries)
	if auth != "Bearer access-1" {
		t.Errorf("Authorization = %q, want the stored access token", auth)
	}

	if ua := env.fake.userAgent(routeEntries); ua != testUserAgent {
		t.Errorf("User-Agent = %q, want %q", ua, testUserAgent)
	}
}

func TestExportDocument_ExportsPlainTextOnly(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.fake.exportBody = "Résumé of the meeting."

	doc, err := env.meet(t).ExportDocument(context.Background(), "doc-file-0001", 1000)
	if err != nil || doc.Text != "Résumé of the meeting." || doc.Truncated {
		t.Fatalf("document = %+v, %v", doc, err)
	}

	raw, _, auth, path := env.fake.last(routeExport)
	// The generated client adds alt=media itself to stream the export body.
	if path != "/drive/v3/files/doc-file-0001/export" || !strings.Contains(raw, "mimeType=text%2Fplain") {
		t.Errorf("export request = %s?%s, want files.export as text/plain", path, raw)
	}

	if auth != "Bearer access-1" {
		t.Errorf("Authorization = %q", auth)
	}
}

func TestExportDocument_CutsAtAByteBoundAndRuneEdge(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)
	env.fake.exportBody = strings.Repeat("é", 10) // 20 bytes

	doc, err := env.meet(t).ExportDocument(context.Background(), "doc-file-0001", 5)
	if err != nil || !doc.Truncated || doc.Text != "éé" {
		t.Errorf("document = %+v, %v; want 2 whole runes and Truncated", doc, err)
	}

	exact, err := env.meet(t).ExportDocument(context.Background(), "doc-file-0001", 20)
	if err != nil || exact.Truncated || len([]rune(exact.Text)) != 10 {
		t.Errorf("exact fit = %+v, %v; want everything, not truncated", exact, err)
	}
}

func TestExportDocument_Refusals(t *testing.T) {
	t.Parallel()

	env := newTestEnv(t)

	for _, id := range []string{"", "short", "../../files", "id with space", "a/b/c/d/e/f/g/h/i/j"} {
		if _, err := env.meet(t).ExportDocument(context.Background(), id, 100); !errors.Is(err, meet.ErrInvalidArgument) {
			t.Errorf("id %q: err = %v, want ErrInvalidArgument", id, err)
		}
	}

	if n := env.fake.count(routeExport); n != 0 {
		t.Errorf("export requests = %d, want 0 for malformed ids", n)
	}

	env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
		if rt != routeExport {
			return false
		}

		w.WriteHeader(http.StatusForbidden)

		return true
	}

	if _, err := env.meet(t).ExportDocument(context.Background(), "doc-file-0001", 100); !errors.Is(err, meet.ErrDriveAccess) {
		t.Errorf("403 err = %v, want ErrDriveAccess", err)
	}

	env.fake.override = func(w http.ResponseWriter, _ *http.Request, rt string) bool {
		if rt != routeExport {
			return false
		}

		w.WriteHeader(http.StatusNotFound)

		return true
	}

	if _, err := env.meet(t).ExportDocument(context.Background(), "doc-file-0001", 100); !errors.Is(err, meet.ErrNotFound) {
		t.Errorf("404 err = %v, want ErrNotFound", err)
	}
}

func TestCutDocument(t *testing.T) {
	t.Parallel()

	if d := cutDocument([]byte("abc"), 3); d.Text != "abc" || d.Truncated {
		t.Errorf("fit = %+v", d)
	}

	if d := cutDocument([]byte("abcd"), 3); d.Text != "abc" || !d.Truncated {
		t.Errorf("cut = %+v", d)
	}

	if d := cutDocument([]byte("a\xffb"), 5); d.Text != "ab" {
		t.Errorf("invalid UTF-8 = %+v, want it dropped", d)
	}
}
