package tools

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/samber/google-meet-mcp/internal/meet"
)

const (
	testAlice          = "Alice"
	testStateGenerated = "FILE_GENERATED"
	testBudget         = "budget"
	testBadToken       = "!!!"
	testMeetingStart   = "2026-12-01T10:00:00Z"
	argDays            = "days"
	// searchBase is the start of the newest meeting of seedSearchMeetings.
	searchBase = "2026-12-10T12:00:00Z"
)

// searchName is the conference of meeting i of seedSearchMeetings.
func searchName(i int) string { return fmt.Sprintf("conferenceRecords/m%02d", i) }

// searchTranscriptName is its transcript.
func searchTranscriptName(i int) string { return searchName(i) + "/transcripts/t" }

// seedSearchMeetings loads n meetings, each with a transcript of 3 entries
// whose text is text(meeting, entry). Meetings 3k to 3k+2 start at the same
// time, k hours before the newest, and are stored oldest first: the search
// order (start time, then name) must come from the tool, not from the fake.
func seedSearchMeetings(f *fakeMeet, n int, text func(meeting, entry int) string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	base, err := time.Parse(time.RFC3339, searchBase)
	if err != nil {
		panic(err)
	}

	f.conferences = nil

	for i := n - 1; i >= 0; i-- {
		name := searchName(i)
		start := base.Add(-time.Duration(i/3) * time.Hour)

		f.conferences = append(f.conferences, meet.ConferenceRecord{
			Name: name, StartTime: start.Format(time.RFC3339), EndTime: start.Add(30 * time.Minute).Format(time.RFC3339),
		})
		f.participants[name] = []meet.Participant{{Name: name + "/participants/p1", Kind: meet.ParticipantSignedIn, DisplayName: testAlice}}
		f.transcripts[name] = []meet.Artifact{{Name: searchTranscriptName(i), State: testStateGenerated, FileID: "doc-" + name}}

		entries := make([]meet.TranscriptEntry, 3)
		for j := range entries {
			entries[j] = meet.TranscriptEntry{
				Name: fmt.Sprintf("%s/entries/e%d", searchTranscriptName(i), j), Participant: name + "/participants/p1",
				Text: text(i, j), StartTime: start.Format(time.RFC3339),
			}
		}

		f.entries[searchTranscriptName(i)] = entries
	}
}

func everyMeetingMentionsBudget(meeting, entry int) string {
	return fmt.Sprintf("meeting %d entry %d: the BUDGET is fixed", meeting, entry)
}

// requireSearchOrder checks that results are the seeded meetings, newest first.
func requireSearchOrder(t *testing.T, results []MeetingSearchResult) {
	t.Helper()

	for i, r := range results {
		if r.Index != i || r.Status != itemOK || r.Conference == nil || r.Conference.Name != searchName(i) {
			t.Fatalf("result %d = %+v, want meeting %s in search order", i, r, searchName(i))
		}
	}
}

func TestSearchMeetings_FindsAcrossMeetings(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 4, func(meeting, entry int) string {
		if meeting == 1 { // m01 never mentions the topic
			return "nothing to see"
		}

		return fmt.Sprintf("m%d e%d: the Budget was approved", meeting, entry)
	})
	h.meet.mu.Lock()
	delete(h.meet.transcripts, searchName(2)) // m02 has no transcript
	h.meet.mu.Unlock()

	var out SearchMeetingsOutput

	h.ok("search_meetings", map[string]any{argQuery: "  BUDGET "}, &out)

	if len(out.Results) != 4 || out.NextCursor != "" {
		t.Fatalf("results = %d, cursor %q; want 4 meetings and no cursor", len(out.Results), out.NextCursor)
	}

	requireSearchOrder(t, out.Results)

	hit := out.Results[0]
	if !hit.HasTranscript || hit.TranscriptID != searchTranscriptName(0) || len(hit.Matches) != 3 || hit.MatchesCapped {
		t.Errorf("matching meeting = %+v", hit)
	}

	none := out.Results[1]
	if !none.HasTranscript || none.TranscriptID != searchTranscriptName(1) || len(none.Matches) != 0 {
		t.Errorf("meeting without a match = %+v", none)
	}

	if want := "4 meetings searched, 2 with matches, 1 without a transcript"; out.Summary != want {
		t.Errorf("summary = %q, want %q", out.Summary, want)
	}
}

func TestSearchMeetings_NamesTheSpeakerAndKeepsTheCase(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 1, func(_, _ int) string { return "the Budget was approved" })

	var out SearchMeetingsOutput

	h.ok("search_meetings", map[string]any{argQuery: "BUDGET"}, &out)

	if m := out.Results[0].Matches[0]; m.Speaker != testAlice || m.Text != "the Budget was approved" {
		t.Errorf("match = %+v, want the speaker named and the original case kept", m)
	}
}

func TestSearchMeetings_MeetingWithoutTranscript(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 1, everyMeetingMentionsBudget)
	h.meet.mu.Lock()
	delete(h.meet.transcripts, searchName(0))
	h.meet.mu.Unlock()

	var out SearchMeetingsOutput

	h.ok("search_meetings", map[string]any{argQuery: testBudget}, &out)

	got := out.Results[0]
	if got.HasTranscript || got.TranscriptID != "" || got.Status != itemOK || len(got.Matches) != 0 {
		t.Errorf("result = %+v", got)
	}

	// The key stays in the JSON when false, and transcript_id is absent.
	raw, err := json.Marshal(got)
	if err != nil || !strings.Contains(string(raw), `"has_transcript":false`) || strings.Contains(string(raw), "transcript_id") {
		t.Errorf("json = %s, err = %v", raw, err)
	}

	if n := h.meet.callsOf("ListTranscriptEntries"); n != 0 {
		t.Errorf("ListTranscriptEntries calls = %d, want 0 for a meeting without a transcript", n)
	}
}

func TestSearchMeetings_PagesWithoutLossOrRepeat(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	// 25 meetings in triples of equal start time: the first page of 10 ends inside a triple.
	seedSearchMeetings(h.meet, 25, everyMeetingMentionsBudget)

	var seen []string

	args := map[string]any{argQuery: testBudget}

	for call := range 5 {
		var out SearchMeetingsOutput

		h.ok("search_meetings", args, &out)

		for _, r := range out.Results {
			seen = append(seen, r.Conference.Name)
		}

		if out.NextCursor == "" {
			if call != 2 {
				t.Errorf("search ended after %d calls, want 3", call+1)
			}

			break
		}

		args = map[string]any{argQuery: testBudget, argCursor: out.NextCursor}
	}

	if len(seen) != 25 {
		t.Fatalf("meetings searched = %d, want 25: %v", len(seen), seen)
	}

	for i, name := range seen {
		if name != searchName(i) {
			t.Fatalf("meeting %d = %s, want %s: not newest first without repeat or loss", i, name, searchName(i))
		}
	}

	// The cursor carries the window: it does not move with the clock.
	h.meet.mu.Lock()
	last := h.meet.lastQuery
	h.meet.mu.Unlock()

	if last.From == "" || last.To == "" {
		t.Errorf("last query = %+v, want a window with From and To set by the cursor", last)
	}
}

func TestSearchMeetings_CapsMatchesPerMeeting(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 1, everyMeetingMentionsBudget)

	h.meet.mu.Lock()
	h.meet.entries[searchTranscriptName(0)] = append(h.meet.entries[searchTranscriptName(0)],
		make([]meet.TranscriptEntry, 7)...)

	for i := 3; i < 10; i++ {
		h.meet.entries[searchTranscriptName(0)][i] = meet.TranscriptEntry{Text: "budget again", Participant: searchName(0) + "/participants/p1"}
	}
	h.meet.mu.Unlock()

	var out SearchMeetingsOutput

	h.ok("search_meetings", map[string]any{argQuery: testBudget}, &out)

	got := out.Results[0]
	if len(got.Matches) != maxMatchesPerMeeting || !got.MatchesCapped {
		t.Errorf("matches = %d, capped = %v; want %d and capped", len(got.Matches), got.MatchesCapped, maxMatchesPerMeeting)
	}
}

func TestSearchMeetings_SnippetIsCut(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 1, func(_, _ int) string { return "budget " + strings.Repeat("long ", 200) })

	var out SearchMeetingsOutput

	h.ok("search_meetings", map[string]any{argQuery: testBudget}, &out)

	m := out.Results[0].Matches[0]
	if len([]rune(m.Text)) != snippetRunes || !m.Truncated {
		t.Errorf("snippet = %d runes, truncated %v; want %d and truncated", len([]rune(m.Text)), m.Truncated, snippetRunes)
	}
}

func TestSearchMeetings_LongTranscriptIsIncomplete(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 1, func(_, _ int) string { return "nothing" })

	h.meet.mu.Lock()
	h.meet.entries[searchTranscriptName(0)] = make([]meet.TranscriptEntry, (maxPagesPerMeeting+2)*transcriptPageSize)
	h.meet.mu.Unlock()

	var out SearchMeetingsOutput

	h.ok("search_meetings", map[string]any{argQuery: testBudget}, &out)

	if got := out.Results[0]; !got.Incomplete || len(got.Matches) != 0 {
		t.Errorf("result = %+v, want incomplete without matches", got)
	}

	if n := h.meet.callsOf("ListTranscriptEntries"); n != maxPagesPerMeeting {
		t.Errorf("ListTranscriptEntries calls = %d, want %d", n, maxPagesPerMeeting)
	}

	if !strings.Contains(out.Summary, "1 only partly searched") {
		t.Errorf("summary = %q", out.Summary)
	}
}

func TestSearchMeetings_BoundsRequestsPerCall(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 30, func(_, _ int) string { return "nothing" })

	var out SearchMeetingsOutput

	h.ok("search_meetings", map[string]any{argQuery: testBudget}, &out)

	if len(out.Results) != searchMeetingsPerCall || out.NextCursor == "" {
		t.Fatalf("results = %d, cursor %q", len(out.Results), out.NextCursor)
	}

	if n := h.meet.callsOf("ListTranscripts"); n != searchMeetingsPerCall {
		t.Errorf("ListTranscripts calls = %d, want %d", n, searchMeetingsPerCall)
	}
}

func TestSearchMeetings_WindowTruncated(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 1, everyMeetingMentionsBudget)

	h.meet.mu.Lock()
	for i := 1; i <= maxWindowPages*recentScanLimit; i++ {
		h.meet.conferences = append(h.meet.conferences, meet.ConferenceRecord{
			Name: fmt.Sprintf("conferenceRecords/old%03d", i), StartTime: "2026-11-01T10:00:00Z",
		})
	}
	h.meet.mu.Unlock()

	var out SearchMeetingsOutput

	h.ok("search_meetings", map[string]any{argQuery: testBudget}, &out)

	if !strings.Contains(out.Summary, fmt.Sprintf("more than %d meetings in the window", maxWindowPages*recentScanLimit)) {
		t.Errorf("summary = %q, want the window truncation named", out.Summary)
	}

	if n := h.meet.callsOf("ListConferences"); n != maxWindowPages {
		t.Errorf("ListConferences calls = %d, want %d", n, maxWindowPages)
	}
}

func TestSearchMeetings_Refusals(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedSearchMeetings(h.meet, 1, everyMeetingMentionsBudget)

	queryMsg := fmt.Sprintf("query must hold 1 to %d characters", maxQueryRunes)
	h.fail("search_meetings", map[string]any{argQuery: "   "}, queryMsg)
	h.fail("search_meetings", map[string]any{argQuery: strings.Repeat("a", maxQueryRunes+1)}, queryMsg)
	h.fail("search_meetings", map[string]any{argQuery: "x", argDays: maxRecentDays + 1}, fmt.Sprintf("days must be between 1 and %d", maxRecentDays))
	h.fail("search_meetings", map[string]any{argQuery: "x", argDays: -1}, fmt.Sprintf("days must be between 1 and %d", maxRecentDays))
	h.fail("search_meetings", map[string]any{argQuery: "x", "space": "nope"},
		fmt.Sprintf("space must look like %q or %q", spaceExample, meetingCodeExample))
	h.fail("search_meetings", map[string]any{argQuery: "x", argCursor: testBadToken},
		"cursor is not valid: pass next_cursor from the previous answer unchanged")

	if n := h.meet.callsOf("ListConferences"); n != 0 {
		t.Errorf("ListConferences calls = %d, want 0: refusals come before any request", n)
	}
}

func TestSearchMeetings_Failures(t *testing.T) {
	t.Parallel()

	t.Run("a revoked grant fails the call", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		seedSearchMeetings(h.meet, 3, everyMeetingMentionsBudget)
		h.meet.setErr("ListTranscripts", meet.ErrUpstreamAuth)
		h.fail("search_meetings", map[string]any{argQuery: testBudget}, msgUpstreamAuth)
	})

	t.Run("an unreadable transcript is a warning", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		seedSearchMeetings(h.meet, 1, everyMeetingMentionsBudget)
		h.meet.setErr("ListTranscriptEntries", meet.ErrNotFound)

		var out SearchMeetingsOutput

		h.ok("search_meetings", map[string]any{argQuery: testBudget}, &out)

		got := out.Results[0]
		if got.Status != itemOK || !got.HasTranscript || len(got.Matches) != 0 || len(got.Warnings) != 1 ||
			got.Warnings[0] != "transcript: "+msgTranscriptGone {
			t.Errorf("result = %+v", got)
		}
	})

	t.Run("a failed meeting list fails the call", func(t *testing.T) {
		t.Parallel()

		h := newHarness(t)
		h.meet.setErr("ListConferences", meet.UpstreamStatusError{Op: "list conferences", Status: 500})

		res := h.call("search_meetings", map[string]any{argQuery: testBudget})
		if !res.IsError || strings.Contains(resultText(res), "budget") {
			t.Errorf("result = %q, error = %v", resultText(res), res.IsError)
		}
	})
}

func TestMeetingsCursor(t *testing.T) {
	t.Parallel()

	good := meetingsCursor{From: "2026-11-10T12:00:00Z", Start: testMeetingStart, Name: "conferenceRecords/c1"}

	got, err := decodeMeetingsCursor(encodeMeetingsCursor(good))
	if err != nil || got != good {
		t.Errorf("round trip = %+v, %v", got, err)
	}

	if got, err := decodeMeetingsCursor(""); err != nil || got != (meetingsCursor{}) {
		t.Errorf("empty cursor = %+v, %v; want the start", got, err)
	}

	bad := []meetingsCursor{
		{},
		{From: good.From, Start: good.Start, Name: "conferenceRecords/c1/../x"},
		{From: good.From, Start: good.Start, Name: "spaces/abc"},
		{From: good.From, Start: "yesterday", Name: good.Name},
		{From: "", Start: good.Start, Name: good.Name},
		{From: good.From, Start: good.Start + strings.Repeat("0", maxCursorLen), Name: good.Name},
	}
	for _, c := range bad {
		if _, err := decodeMeetingsCursor(encodeMeetingsCursor(c)); err == nil {
			t.Errorf("cursor %+v accepted", c)
		}
	}

	for _, s := range []string{testBadToken, "e30", "bm90LWpzb24"} {
		if _, err := decodeMeetingsCursor(s); err == nil {
			t.Errorf("cursor %q accepted", s)
		}
	}
}

func TestPendingMeetings(t *testing.T) {
	t.Parallel()

	rec := func(name, start string) meet.ConferenceRecord {
		return meet.ConferenceRecord{Name: "conferenceRecords/" + name, StartTime: start}
	}

	recs := []meet.ConferenceRecord{
		rec("b", testMeetingStart),
		rec("old", "2026-11-01T10:00:00Z"),
		rec("a", testMeetingStart),
		rec("new", "2026-12-02T10:00:00Z"),
		rec("nostart", ""),
		rec("garbage", "soon"),
	}

	names := func(in []meet.ConferenceRecord) string {
		var parts []string
		for _, r := range in {
			parts = append(parts, strings.TrimPrefix(r.Name, "conferenceRecords/"))
		}

		return strings.Join(parts, " ")
	}

	all, unordered := pendingMeetings(recs, meetingsCursor{})
	if got := names(all); got != "new a b old" || unordered != 2 {
		t.Errorf("all = %q, unordered %d; want newest first, ties by name, 2 without a start", got, unordered)
	}

	// After (a, 2026-12-01): the tie breaks on the name, so b is still to come.
	after, _ := pendingMeetings(recs, meetingsCursor{Start: testMeetingStart, Name: "conferenceRecords/a"})
	if got := names(after); got != "b old" {
		t.Errorf("after a = %q, want %q", got, "b old")
	}

	// A different notation of the same instant is the same instant.
	same, _ := pendingMeetings(recs, meetingsCursor{Start: "2026-12-01T11:00:00+01:00", Name: "conferenceRecords/b"})
	if got := names(same); got != "old" {
		t.Errorf("after b = %q, want %q", got, "old")
	}
}

func TestGetMeetingRecap(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 3)

	var out RecapOutput

	h.ok("get_meeting_recap", map[string]any{argConference: testConference}, &out)

	if out.Conference.Name != testConference || out.Participants != 3 || len(out.Recordings) != 1 || len(out.SmartNotes) != 1 {
		t.Fatalf("recap = %+v", out)
	}

	if !out.HasTranscript || out.TranscriptID != testTranscript || len(out.Transcripts) != 1 {
		t.Errorf("transcript = %v %q %+v", out.HasTranscript, out.TranscriptID, out.Transcripts)
	}

	if !strings.HasPrefix(out.NotesText, "Summary: ship it.") || out.NotesTruncated || len(out.Warnings) != 0 {
		t.Errorf("notes = %q, truncated %v, warnings %v", out.NotesText, out.NotesTruncated, out.Warnings)
	}

	if want := "3 participants, transcript available, smart notes included"; out.Summary != want {
		t.Errorf("summary = %q, want %q", out.Summary, want)
	}

	requireOnlyNotesExported(t, h.meet)
}

// requireOnlyNotesExported checks that the one id sent to Drive is the one
// Meet named for the smart note.
func requireOnlyNotesExported(t *testing.T, f *fakeMeet) {
	t.Helper()

	f.mu.Lock()
	exported := append([]string(nil), f.exported...)
	f.mu.Unlock()

	if len(exported) != 1 || exported[0] != testNotesFile {
		t.Errorf("exported = %v, want [%s]", exported, testNotesFile)
	}
}

func TestGetMeetingRecap_ResponseFormat(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)

	var concise, detailed RecapOutput

	h.ok("get_meeting_recap", map[string]any{argConference: testConference}, &concise)
	h.ok("get_meeting_recap", map[string]any{argConference: testConference, argFormat: formatDetailed}, &detailed)

	if concise.Conference.ExpireTime != "" || detailed.Conference.ExpireTime == "" {
		t.Errorf("expire_time: concise %q, detailed %q", concise.Conference.ExpireTime, detailed.Conference.ExpireTime)
	}
}

func TestGetMeetingRecap_NoTranscript(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)
	h.meet.mu.Lock()
	delete(h.meet.transcripts, testConference)
	h.meet.mu.Unlock()

	var out RecapOutput

	res := h.ok("get_meeting_recap", map[string]any{argConference: testConference}, &out)

	if out.HasTranscript || out.TranscriptID != "" || len(out.Transcripts) != 0 {
		t.Errorf("recap = %+v", out)
	}

	raw, err := json.Marshal(res.StructuredContent)
	if err != nil || !strings.Contains(string(raw), `"has_transcript":false`) || strings.Contains(string(raw), "transcript_id") {
		t.Errorf("json = %s, err = %v", raw, err)
	}

	if !strings.Contains(out.Summary, "no transcript") {
		t.Errorf("summary = %q", out.Summary)
	}
}

// recapWith seeds one meeting, lets edit change it, and returns its recap.
func recapWith(t *testing.T, edit func(f *fakeMeet)) (RecapOutput, *fakeMeet) {
	t.Helper()

	h := newHarness(t)
	seedMeeting(h.meet, 1)

	h.meet.mu.Lock()
	edit(h.meet)
	h.meet.mu.Unlock()

	var out RecapOutput

	h.ok("get_meeting_recap", map[string]any{argConference: testConference}, &out)

	return out, h.meet
}

func TestGetMeetingRecap_DriveAccessRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)
	h.meet.setErr("ExportDocument", meet.ErrDriveAccess)

	var out RecapOutput

	h.ok("get_meeting_recap", map[string]any{argConference: testConference}, &out)

	if out.NotesText != "" || len(out.Warnings) != 1 || out.Warnings[0] != "smart notes: "+msgDriveAccess || !out.HasTranscript {
		t.Errorf("recap = %+v", out)
	}

	if !strings.Contains(out.Summary, "smart notes not read") {
		t.Errorf("summary = %q", out.Summary)
	}
}

func TestGetMeetingRecap_NoteNotGeneratedYet(t *testing.T) {
	t.Parallel()

	out, f := recapWith(t, func(f *fakeMeet) { f.smartNotes[testConference][0].FileID = "" })

	if out.NotesText != "" || len(out.Warnings) != 1 || out.Warnings[0] != "smart notes: "+msgDocumentNotReady {
		t.Errorf("recap = %+v", out)
	}

	if n := f.callsOf("ExportDocument"); n != 0 {
		t.Errorf("ExportDocument calls = %d, want 0", n)
	}
}

func TestGetMeetingRecap_DocumentGone(t *testing.T) {
	t.Parallel()

	out, _ := recapWith(t, func(f *fakeMeet) { delete(f.docs, testNotesFile) })

	if len(out.Warnings) != 1 || out.Warnings[0] != "smart notes: "+msgNoDocument {
		t.Errorf("warnings = %v", out.Warnings)
	}
}

func TestGetMeetingRecap_NotesAreCut(t *testing.T) {
	t.Parallel()

	out, _ := recapWith(t, func(f *fakeMeet) { f.docs[testNotesFile] = strings.Repeat("é", recapNotesRunes+50) })

	if len([]rune(out.NotesText)) != recapNotesRunes || !out.NotesTruncated {
		t.Errorf("notes = %d runes, truncated %v", len([]rune(out.NotesText)), out.NotesTruncated)
	}
}

func TestGetMeetingRecap_Failures(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	seedMeeting(h.meet, 1)

	h.fail("get_meeting_recap", map[string]any{argConference: "bad"}, fmt.Sprintf("conference must look like %q", conferenceExample))
	h.fail("get_meeting_recap", map[string]any{argConference: "conferenceRecords/missing"}, msgConferenceNotFound)
	h.fail("get_meeting_recap", map[string]any{argConference: testConference, argFormat: "huge"}, `response_format must be "concise" or "detailed"`)

	// A failed part only warns...
	h.meet.setErr("ListRecordings", meet.UpstreamStatusError{Op: "list recordings", Status: 403})

	var out RecapOutput

	h.ok("get_meeting_recap", map[string]any{argConference: testConference}, &out)

	if len(out.Warnings) != 1 || !strings.HasPrefix(out.Warnings[0], "recordings: ") || !out.HasTranscript {
		t.Errorf("warnings = %v", out.Warnings)
	}

	// ...but a revoked grant ends the call.
	h.meet.setErr("ListTranscripts", meet.ErrUpstreamAuth)
	h.fail("get_meeting_recap", map[string]any{argConference: testConference}, msgUpstreamAuth)
}

func TestRecapAndSearchMeetingsNeverLogMeetingContent(t *testing.T) {
	t.Parallel()

	h, buf := logHarness(t, slog.LevelDebug)
	seedMeeting(h.meet, 1)

	h.meet.mu.Lock()
	h.meet.entries[testTranscript][0].Text = transcriptSecret
	h.meet.docs[testNotesFile] = transcriptSecret
	h.meet.mu.Unlock()

	h.ok("get_meeting_recap", map[string]any{argConference: testConference}, nil)
	h.ok("search_meetings", map[string]any{argQuery: "launch"}, nil)

	if strings.Contains(buf.String(), transcriptSecret) || strings.Contains(strings.ToLower(buf.String()), "swordfish") {
		t.Errorf("a log line holds meeting content:\n%s", buf.String())
	}

	for _, tool := range []string{"get_meeting_recap", "search_meetings"} {
		if rec := toolLine(t, buf, tool); rec["result"] != nil {
			t.Errorf("%s logged a result: %v", tool, rec["result"])
		}
	}
}
