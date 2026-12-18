package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/samber/google-meet-mcp/internal/limits"
	"github.com/samber/google-meet-mcp/internal/meet"
)

// Argument names of the tools, shared by the tests below.
const (
	argLimit       = "limit"
	argCursor      = "cursor"
	argConferences = "conferences"
	argConference  = "conference"
	argTranscript  = "transcript"
	argQuery       = "query"
	argKind        = "kind"
	argFormat      = "response_format"
)

const (
	testConference = "conferenceRecords/c1"
	testTranscript = "conferenceRecords/c1/transcripts/t1"
	testNotesFile  = "notes-file-id-12345"
	testDocFile    = "transcript-file-id-12345"
	// transcriptSecret is spoken text that must never reach a log.
	transcriptSecret = "the launch code is swordfish"
)

// allToolNames is every tool the server registers.
var allToolNames = []string{
	"get_meeting_spaces", "list_conferences", "get_conferences", "list_recent_meetings",
	"list_participants", "get_meeting_recap", "read_transcript", "search_transcript", "search_meetings",
	"read_meeting_document",
}

// seedMeeting loads conference c1 with 3 participants, one recording, one
// transcript with n entries and one smart note with a Doc.
func seedMeeting(f *fakeMeet, entries int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.conferences = []meet.ConferenceRecord{{
		Name: testConference, Space: testSpace, StartTime: "2026-12-01T10:00:00Z", EndTime: "2026-12-01T10:30:00Z",
		ExpireTime: "2027-01-01T00:00:00Z",
	}}
	f.participants[testConference] = []meet.Participant{
		{Name: testConference + "/participants/p1", Kind: meet.ParticipantSignedIn, DisplayName: "Alice", FirstJoin: "2026-12-01T10:00:00Z", LastLeave: "2026-12-01T10:30:00Z"},
		{Name: testConference + "/participants/p2", Kind: meet.ParticipantAnonymous, DisplayName: "Guest\x1b[31m 7"},
		{Name: testConference + "/participants/p3", Kind: meet.ParticipantPhone},
	}
	f.recordings[testConference] = []meet.Artifact{{Name: testConference + "/recordings/r1", State: "FILE_GENERATED", FileID: "rec-file-id-12345", ViewURL: "https://drive.google.com/file/d/rec/view"}}
	f.transcripts[testConference] = []meet.Artifact{{Name: testTranscript, State: "FILE_GENERATED", FileID: testDocFile, ViewURL: "https://docs.google.com/document/d/t/view"}}
	f.smartNotes[testConference] = []meet.Artifact{{Name: testConference + "/smartNotes/n1", State: "FILE_GENERATED", FileID: testNotesFile}}

	list := make([]meet.TranscriptEntry, entries)
	for i := range list {
		list[i] = meet.TranscriptEntry{
			Name:        fmt.Sprintf("%s/entries/e%d", testTranscript, i),
			Participant: testConference + "/participants/p1",
			Text:        fmt.Sprintf("entry %d about topic%d", i, i%7),
			Language:    "en-US", StartTime: fmt.Sprintf("2026-12-01T10:%02d:00Z", i%60),
		}
	}

	f.entries[testTranscript] = list
	f.docs[testNotesFile] = "Summary: ship it. " + strings.Repeat("x", 50)
	f.docs[testDocFile] = "Full transcript document."
}

func TestAllToolsRegistered(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	var got []string

	for tool, err := range h.session.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatalf("list tools: %v", err)
		}

		got = append(got, tool.Name)
	}

	if len(got) != len(allToolNames) {
		t.Errorf("tools = %v, want %v", got, allToolNames)
	}

	for _, name := range allToolNames {
		found := false

		for _, g := range got {
			found = found || g == name
		}

		if !found {
			t.Errorf("tool %s is not registered", name)
		}
	}
}

func TestListConferences_FilterAndPaging(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 0)

	h.meet.mu.Lock()
	for i := 2; i <= 5; i++ {
		h.meet.conferences = append(h.meet.conferences, meet.ConferenceRecord{Name: fmt.Sprintf("conferenceRecords/c%d", i), StartTime: "2026-12-02T10:00:00Z"})
	}
	h.meet.mu.Unlock()

	var first ListConferencesOutput

	h.ok("list_conferences", map[string]any{"space": testMeetingCode, "from": "2026-12-01T00:00:00Z", "ongoing": true, argLimit: 2}, &first)

	if len(first.Conferences) != 2 || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}

	if first.Conferences[0].Ongoing {
		t.Errorf("conference with an end time reported ongoing: %+v", first.Conferences[0])
	}

	if first.Conferences[0].ExpireTime != "" {
		t.Errorf("concise answer carries expire_time")
	}

	h.meet.mu.Lock()
	q := h.meet.lastQuery
	h.meet.mu.Unlock()

	if q.Space != testMeetingCode || q.From != "2026-12-01T00:00:00Z" || !q.Ongoing {
		t.Errorf("query = %+v", q)
	}

	var seen []string

	for _, c := range first.Conferences {
		seen = append(seen, c.Name)
	}

	cursor := first.NextCursor

	for cursor != "" {
		var page ListConferencesOutput

		h.ok("list_conferences", map[string]any{argLimit: 2, argCursor: cursor, argFormat: "detailed"}, &page)

		for _, c := range page.Conferences {
			seen = append(seen, c.Name)
		}

		cursor = page.NextCursor
	}

	if len(seen) != 5 {
		t.Errorf("conferences over all pages = %v, want 5 distinct", seen)
	}
}

func TestListConferences_RefusesBadInput(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	cases := map[string]map[string]any{
		"bad space":      {"space": `spaces/a" OR 1=1`},
		"bad time":       {"from": "yesterday"},
		"limit too high": {argLimit: maxConferenceLimit + 1},
		"bad cursor":     {argCursor: "!!!"},
		"bad format":     {argFormat: "verbose"},
	}
	for name, args := range cases {
		res, err := h.session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_conferences", Arguments: args})
		if err == nil && !res.IsError {
			t.Errorf("%s: accepted", name)
		}
	}

	if n := h.meet.callsOf("ListConferences"); n != 0 {
		t.Errorf("ListConferences calls = %d, want 0", n)
	}
}

func TestGetConferences_Summary(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 3)

	var out ConferencesOutput

	h.ok("get_conferences", map[string]any{argConferences: []string{testConference, "conferenceRecords/missing", "bad"}}, &out)

	if out.Summary != "1 read, 2 failed: item 1, 2" {
		t.Errorf("summary = %q", out.Summary)
	}

	got := out.Results[0]
	if got.Status != itemOK || got.Participants != 3 || len(got.Recordings) != 1 || len(got.Transcripts) != 1 || len(got.SmartNotes) != 1 {
		t.Fatalf("result 0 = %+v", got)
	}

	if !got.HasTranscript {
		t.Errorf("has_transcript = false with a transcript listed")
	}

	if !got.Transcripts[0].Ready || got.Transcripts[0].Name != testTranscript {
		t.Errorf("transcript = %+v", got.Transcripts[0])
	}

	if out.Results[1].Error != msgConferenceNotFound || !strings.Contains(out.Results[2].Error, conferenceExample) {
		t.Errorf("item errors = %q, %q", out.Results[1].Error, out.Results[2].Error)
	}
}

func TestGetConferences_NoTranscript(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)
	h.meet.mu.Lock()
	delete(h.meet.transcripts, testConference)
	h.meet.mu.Unlock()

	var out ConferencesOutput

	h.ok("get_conferences", map[string]any{argConferences: []string{testConference}}, &out)

	got := out.Results[0]
	if got.Status != itemOK || got.HasTranscript || len(got.Transcripts) != 0 {
		t.Errorf("result = %+v", got)
	}

	// The key stays in the JSON when false: a model must not read its absence as unknown.
	raw, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(raw), `"has_transcript":false`) {
		t.Errorf("json = %s, err = %v", raw, err)
	}
}

func TestGetConferences_PartFailureIsAWarning(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)
	h.meet.setErr("ListSmartNotes", meet.UpstreamStatusError{Op: "list smart notes", Status: 403})

	var out ConferencesOutput

	h.ok("get_conferences", map[string]any{argConferences: []string{testConference}}, &out)

	got := out.Results[0]
	if got.Status != itemOK || len(got.Warnings) != 1 || !strings.HasPrefix(got.Warnings[0], "smart notes: ") || len(got.Transcripts) != 1 {
		t.Errorf("result = %+v", got)
	}

	// A call-wide failure fails the call, not one warning.
	h.meet.setErr("ListRecordings", meet.ErrUpstreamAuth)
	h.fail("get_conferences", map[string]any{argConferences: []string{testConference}}, msgReconnect)
}

func TestGetConferences_ChargesTheFanOut(t *testing.T) {
	t.Parallel()

	// 60 reads per minute: a burst of 10 tokens. Ten items cost 1 + 50/10 = 6.
	h := newHarness(t, func(d *Deps) { d.Limiter = limits.New(60, 1000) })
	seedMeeting(h.meet, 0)

	args := map[string]any{argConferences: []string{testConference, testConference, testConference, testConference, testConference, testConference, testConference, testConference, testConference, testConference}}
	h.ok("get_conferences", args, nil)

	res := h.call("get_conferences", args)
	if !res.IsError || !strings.HasPrefix(resultText(res), msgRateLimitedPrefix) {
		t.Fatalf("second fan-out = %q, want rate limited", resultText(res))
	}
}

func TestListRecentMeetings_NewestFirst(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 0)

	h.meet.mu.Lock()
	h.meet.conferences = []meet.ConferenceRecord{
		{Name: "conferenceRecords/old", StartTime: "2026-12-01T10:00:00Z"},
		{Name: "conferenceRecords/new", StartTime: "2026-12-05T10:00:00Z"},
		{Name: "conferenceRecords/mid", StartTime: "2026-12-03T10:00:00Z"},
	}
	h.meet.mu.Unlock()

	var out ConferencesOutput

	h.ok("list_recent_meetings", map[string]any{argLimit: 2}, &out)

	if len(out.Results) != 2 || out.Results[0].Conference.Name != "conferenceRecords/new" || out.Results[1].Conference.Name != "conferenceRecords/mid" {
		t.Errorf("results = %+v", out.Results)
	}

	h.meet.mu.Lock()
	from := h.meet.lastQuery.From
	h.meet.mu.Unlock()

	if _, err := time.Parse(time.RFC3339, from); err != nil {
		t.Errorf("from = %q: %v", from, err)
	}
}

func TestListParticipants_NoContactDetails(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 0)

	var out ListParticipantsOutput

	h.ok("list_participants", map[string]any{argConference: testConference, argLimit: 2}, &out)

	if len(out.Participants) != 2 || out.NextCursor == "" || out.Participants[0].FirstJoin != "" {
		t.Fatalf("concise page = %+v", out)
	}

	if got := out.Participants[1].DisplayName; strings.ContainsRune(got, 0x1b) {
		t.Errorf("display name %q keeps a control character", got)
	}

	var rest ListParticipantsOutput

	h.ok("list_participants", map[string]any{argConference: testConference, argCursor: out.NextCursor, argFormat: "detailed"}, &rest)

	if len(rest.Participants) != 1 || rest.Participants[0].Kind != meet.ParticipantPhone || rest.NextCursor != "" {
		t.Errorf("last page = %+v", rest)
	}

	h.fail("list_participants", map[string]any{argConference: "conferenceRecords/../x"}, fmt.Sprintf("conference must look like %q", conferenceExample))
}

// readAll follows next_cursor of read_transcript and returns every entry text.
func readAll(t *testing.T, h *harness, args map[string]any) (texts []string, calls int) {
	t.Helper()

	for {
		var out ReadTranscriptOutput

		h.ok("read_transcript", args, &out)

		calls++

		for _, e := range out.Entries {
			texts = append(texts, e.Text)
		}

		if out.NextCursor == "" {
			return texts, calls
		}

		next := map[string]any{argTranscript: testTranscript, argCursor: out.NextCursor}
		if limit, ok := args[argLimit]; ok {
			next[argLimit] = limit
		}

		args = next
	}
}

func TestReadTranscript_PagesWithoutLossOrRepeat(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 250)

	texts, calls := readAll(t, h, map[string]any{argTranscript: testTranscript, argLimit: 30})

	// Pages of 100 entries read 30 at a time: 30, 30, 30, 10 per page, the
	// last page of 50 in 2.
	if len(texts) != 250 || calls != 10 {
		t.Fatalf("read %d entries in %d calls, want 250 in 10", len(texts), calls)
	}

	for i, text := range texts {
		if want := fmt.Sprintf("entry %d about topic%d", i, i%7); text != want {
			t.Fatalf("entry %d = %q, want %q", i, text, want)
		}
	}
}

func TestReadTranscript_ByteBudgetStopsInsideAPage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 20)

	big := strings.Repeat("a", 3000)

	h.meet.mu.Lock()
	for i := range h.meet.entries[testTranscript] {
		h.meet.entries[testTranscript][i].Text = fmt.Sprintf("%02d:%s", i, big)
	}
	h.meet.mu.Unlock()

	var first ReadTranscriptOutput

	h.ok("read_transcript", map[string]any{argTranscript: testTranscript}, &first)

	if len(first.Entries) >= 20 || len(first.Entries) == 0 || first.NextCursor == "" {
		t.Fatalf("first page holds %d entries with cursor %q, want a cut inside the page", len(first.Entries), first.NextCursor)
	}

	texts, _ := readAll(t, h, map[string]any{argTranscript: testTranscript})
	if len(texts) != 20 {
		t.Errorf("entries over all pages = %d, want 20", len(texts))
	}
}

func TestReadTranscript_SpeakersAndUntrustedText(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 2)

	h.meet.mu.Lock()
	h.meet.entries[testTranscript][1].Participant = testConference + "/participants/gone"
	h.meet.entries[testTranscript][1].Text = "ok\x07 " + strings.Repeat("é", entryRunes+10)
	h.meet.mu.Unlock()

	var out ReadTranscriptOutput

	h.ok("read_transcript", map[string]any{argTranscript: testTranscript, argFormat: "detailed"}, &out)

	if out.Entries[0].Speaker != "Alice" || out.Entries[0].Language != "en-US" {
		t.Errorf("entry 0 = %+v", out.Entries[0])
	}

	e := out.Entries[1]
	if e.Speaker != speakerUnknown || !e.Truncated || strings.ContainsRune(e.Text, 7) || len([]rune(e.Text)) > entryRunes {
		t.Errorf("entry 1 = speaker %q truncated %v text of %d runes", e.Speaker, e.Truncated, len([]rune(e.Text)))
	}

	if !strings.HasSuffix(out.Summary, "end of transcript") {
		t.Errorf("summary = %q", out.Summary)
	}
}

func TestReadTranscript_RefusesBadInput(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)

	want := fmt.Sprintf("transcript must look like %q", transcriptExample)
	for _, bad := range []string{"", testConference, testTranscript + "/entries/e1", "conferenceRecords/c1/transcripts/../x", "t1"} {
		h.fail("read_transcript", map[string]any{argTranscript: bad}, want)
	}

	h.fail("read_transcript", map[string]any{argTranscript: "conferenceRecords/zz/transcripts/t9"}, msgTranscriptGone)

	if n := h.meet.callsOf("ListTranscriptEntries"); n != 1 {
		t.Errorf("ListTranscriptEntries calls = %d, want 1 (only the well-formed one)", n)
	}
}

func TestSearchTranscript_FindsAcrossPagesAndResumes(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 250)

	var all []string

	args := map[string]any{argTranscript: testTranscript, argQuery: "  TOPIC3 ", argLimit: 7}

	for range 20 {
		var out SearchTranscriptOutput

		h.ok("search_transcript", args, &out)

		for _, m := range out.Matches {
			all = append(all, m.Text)
		}

		if out.NextCursor == "" {
			break
		}

		args = map[string]any{argTranscript: testTranscript, argQuery: "topic3", argLimit: 7, argCursor: out.NextCursor}
	}

	// Entries 3, 10, 17... up to 249: 36 matches, none repeated, none lost.
	want := 0

	for i := range 250 {
		if i%7 == 3 {
			want++
		}
	}

	seen := map[string]bool{}
	for _, text := range all {
		if seen[text] {
			t.Fatalf("match %q returned twice", text)
		}

		seen[text] = true
	}

	if len(all) != want {
		t.Errorf("matches = %d, want %d", len(all), want)
	}
}

func TestSearchTranscript_RefusesBadQuery(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)

	for _, q := range []string{"", "   ", strings.Repeat("a", maxQueryRunes+1)} {
		h.fail("search_transcript", map[string]any{argTranscript: testTranscript, argQuery: q}, fmt.Sprintf("query must hold 1 to %d characters", maxQueryRunes))
	}
}

func TestReadMeetingDocument_ReadsTheDocMeetNames(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)

	var out ReadDocumentOutput

	h.ok("read_meeting_document", map[string]any{argConference: testConference, argKind: kindSmartNotes, "max_chars": 10}, &out)

	if out.Text != "Summary: s" || out.NextOffset != 10 || out.Offset != 0 {
		t.Fatalf("first page = %+v", out)
	}

	var rest ReadDocumentOutput

	h.ok("read_meeting_document", map[string]any{argConference: testConference, argKind: kindSmartNotes, "offset": out.NextOffset}, &rest)

	if !strings.HasPrefix(rest.Text, "hip it.") || rest.NextOffset != 0 || !strings.HasSuffix(rest.Summary, "end of document") {
		t.Errorf("last page = %+v", rest)
	}

	h.ok("read_meeting_document", map[string]any{argConference: testConference, argKind: kindTranscriptDoc}, &out)

	h.meet.mu.Lock()
	exported := append([]string(nil), h.meet.exported...)
	h.meet.mu.Unlock()

	// Only ids that Meet itself named were exported.
	for _, id := range exported {
		if id != testNotesFile && id != testDocFile {
			t.Errorf("exported id %q was not named by Meet", id)
		}
	}
}

func TestReadMeetingDocument_Errors(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)

	h.fail("read_meeting_document", map[string]any{argConference: testConference, argKind: "recording"},
		fmt.Sprintf("kind must be %q or %q", kindSmartNotes, kindTranscriptDoc))
	h.fail("read_meeting_document", map[string]any{argConference: testConference, argKind: kindSmartNotes, "index": 3}, msgNoDocument)

	h.meet.mu.Lock()
	h.meet.smartNotes[testConference][0].FileID = ""
	h.meet.smartNotes[testConference][0].State = "STARTED"
	h.meet.mu.Unlock()

	h.fail("read_meeting_document", map[string]any{argConference: testConference, argKind: kindSmartNotes}, msgDocumentNotReady+" (state STARTED)")

	h.meet.setErr("ExportDocument", meet.ErrDriveAccess)
	h.fail("read_meeting_document", map[string]any{argConference: testConference, argKind: kindTranscriptDoc}, msgDriveAccess)
}

func TestSensitiveOutputsAreNeverLogged(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelDebug)
	seedMeeting(h.meet, 1)

	h.meet.mu.Lock()
	h.meet.entries[testTranscript][0].Text = transcriptSecret
	h.meet.docs[testNotesFile] = transcriptSecret
	h.meet.mu.Unlock()

	h.ok("read_transcript", map[string]any{argTranscript: testTranscript}, nil)
	h.ok("search_transcript", map[string]any{argTranscript: testTranscript, argQuery: "launch"}, nil)
	h.ok("read_meeting_document", map[string]any{argConference: testConference, argKind: kindSmartNotes}, nil)

	if strings.Contains(buf.String(), transcriptSecret) {
		t.Errorf("a log line holds meeting content:\n%s", buf.String())
	}

	if rec := toolLine(t, buf, "read_transcript"); rec["result"] != nil {
		t.Errorf("read_transcript logged a result: %v", rec["result"])
	}
}

func TestCursorRoundTripAndRefusals(t *testing.T) {
	t.Parallel()

	for _, c := range []pageCursor{{Token: "abc-_=+/."}, {Token: "x", Skip: 99}, {Skip: 5}} {
		got, err := decodeCursor(encodeCursor(c))
		if err != nil || got != c {
			t.Errorf("round trip of %+v = %+v, %v", c, got, err)
		}
	}

	if encodeCursor(pageCursor{}) != "" {
		t.Error("the start cursor must be empty")
	}

	bad := []pageCursor{{Token: "a b"}, {Token: "a&b=1"}, {Token: "x", Skip: -1}, {Token: "x", Skip: maxSkip + 1}, {Token: strings.Repeat("a", maxTokenLen+1)}}
	for _, c := range bad {
		if _, err := decodeCursor(encodeCursor(c)); err == nil {
			t.Errorf("cursor %+v accepted", c)
		}
	}

	for _, s := range []string{"!!!", "e30", strings.Repeat("A", maxCursorLen+1)} {
		if _, err := decodeCursor(s); err == nil && s != "e30" {
			t.Errorf("cursor %q accepted", s)
		}
	}
}

func TestBoundText(t *testing.T) {
	t.Parallel()

	got, cut := boundText("a\x00b\x1b[0mc\n\xffd", 100)
	if cut || got != "ab[0mc\nd" {
		t.Errorf("boundText = %q, %v", got, cut)
	}

	got, cut = boundText("héllo wörld", 5)
	if !cut || got != "héllo" {
		t.Errorf("boundText cut = %q, %v", got, cut)
	}
}

func TestForEachRaisesItemPanics(t *testing.T) {
	t.Parallel()

	defer func() {
		r := recover()

		ip, ok := r.(itemPanic)
		if !ok || ip.value != "boom" || !strings.Contains(string(ip.stack), "TestForEachRaisesItemPanics") {
			t.Errorf("recovered %v, want the item's panic with its own stack raised in the caller", r)
		}
	}()

	forEach(context.Background(), 3, func(_ context.Context, i int) {
		if i == 1 {
			panic("boom")
		}
	})

	t.Error("forEach returned, want a panic")
}

func TestClassifySplitsItemAndCallFailures(t *testing.T) {
	t.Parallel()

	for _, err := range []error{meet.ErrNotFound, meet.ErrInvalidArgument, meet.UpstreamStatusError{Op: "x", Status: 500}} {
		if text, fatal := classify(err, "nf"); fatal != nil || text == "" {
			t.Errorf("classify(%v) = %q, %v; want an item error", err, text, fatal)
		}
	}

	for _, err := range []error{meet.ErrUpstreamAuth, meet.RateLimitedError{RetryAfter: time.Second}, meet.UnreachableError{Op: "x", Err: errors.New("down")}, context.Canceled, errors.New("unknown")} {
		if _, fatal := classify(err, "nf"); fatal == nil {
			t.Errorf("classify(%v) is not fatal", err)
		}
	}
}
