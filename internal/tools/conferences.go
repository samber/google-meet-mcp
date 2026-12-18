package tools

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/samber/google-meet-mcp/internal/meet"
)

// Limits of the conference tools.
const (
	// maxConferenceItems bounds get_conferences: each item costs up to 5
	// Google requests (record, participants, three artifact lists).
	maxConferenceItems = 10
	// requestsPerConference is those requests, charged before the first.
	requestsPerConference = 5
	// defaultConferenceLimit and maxConferenceLimit bound list_conferences.
	defaultConferenceLimit = 20
	maxConferenceLimit     = 50
	// defaultParticipantLimit and maxParticipantLimit bound list_participants
	// (Google's own page maximum is 100).
	defaultParticipantLimit = 50
	maxParticipantLimit     = 100
	// summaryParticipantPage is how many participants get_conferences counts:
	// one full page, flagged when there are more.
	summaryParticipantPage = 100
	// Bounds of list_recent_meetings. recentScanLimit is the page read to
	// find the newest ones: Google does not document an order, so the page is
	// sorted here.
	defaultRecentDays  = 14
	maxRecentDays      = 90
	defaultRecentLimit = 5
	maxRecentLimit     = 10
	recentScanLimit    = 100
	hoursPerDay        = 24
	// msgConferenceNotFound is the wording of a 404 on a conference record.
	msgConferenceNotFound = "conference record not found or not visible to you"
)

// ConferenceOutput is one run of a meeting in a space.
type ConferenceOutput struct {
	Name       string `json:"name" jsonschema:"conference record id, conferenceRecords/{id}"`
	Space      string `json:"space,omitempty" jsonschema:"space the meeting ran in"`
	StartTime  string `json:"start_time,omitempty" jsonschema:"RFC 3339"`
	EndTime    string `json:"end_time,omitempty" jsonschema:"RFC 3339, absent while the meeting runs"`
	Ongoing    bool   `json:"ongoing,omitempty" jsonschema:"true while the meeting has not ended"`
	ExpireTime string `json:"expire_time,omitempty" jsonschema:"when Google drops the record, detailed format only"`
}

func toConferenceOutput(c meet.ConferenceRecord, detailed bool) ConferenceOutput {
	out := ConferenceOutput{
		Name: c.Name, Space: c.Space, StartTime: c.StartTime, EndTime: c.EndTime, Ongoing: c.EndTime == "",
	}
	if detailed {
		out.ExpireTime = c.ExpireTime
	}

	return out
}

// ArtifactOutput is a recording, transcript or smart note of a conference.
// It holds metadata and a link, never the content.
type ArtifactOutput struct {
	Name      string `json:"name" jsonschema:"resource id; pass a transcript id to read_transcript"`
	State     string `json:"state,omitempty" jsonschema:"STARTED, ENDED or FILE_GENERATED"`
	StartTime string `json:"start_time,omitempty" jsonschema:"RFC 3339"`
	EndTime   string `json:"end_time,omitempty" jsonschema:"RFC 3339"`
	Ready     bool   `json:"ready" jsonschema:"true once Google generated the file"`
	ViewURL   string `json:"view_url,omitempty" jsonschema:"browser link to the saved file"`
}

func toArtifacts(in []meet.Artifact) []ArtifactOutput {
	out := make([]ArtifactOutput, 0, len(in))
	for _, a := range in {
		out = append(out, ArtifactOutput{
			Name: a.Name, State: a.State, StartTime: a.StartTime, EndTime: a.EndTime,
			Ready: a.FileID != "", ViewURL: a.ViewURL,
		})
	}

	return out
}

// ConferenceSummary is a conference with its participant count and the
// artifacts Meet holds for it.
type ConferenceSummary struct {
	Index            int               `json:"index" jsonschema:"position of the item in the request, from 0"`
	Status           string            `json:"status" jsonschema:"ok, error or not_started"`
	Conference       *ConferenceOutput `json:"conference,omitempty"`
	Participants     int               `json:"participants,omitempty" jsonschema:"participants counted, at most 100"`
	ParticipantsMore bool              `json:"participants_more,omitempty" jsonschema:"true when more than 100 joined: use list_participants"`
	Recordings       []ArtifactOutput  `json:"recordings,omitempty"`
	HasTranscript    bool              `json:"has_transcript" jsonschema:"true when Meet lists at least one transcript for this meeting; false means none was recorded, or the transcripts warning explains why they could not be read"`
	Transcripts      []ArtifactOutput  `json:"transcripts,omitempty" jsonschema:"pass a name to read_transcript or search_transcript"`
	SmartNotes       []ArtifactOutput  `json:"smart_notes,omitempty" jsonschema:"read their text with read_meeting_document"`
	Warnings         []string          `json:"warnings,omitempty" jsonschema:"parts that could not be read, such as smart notes"`
	Error            string            `json:"error,omitempty"`
}

// ListConferencesInput is the list_conferences input.
type ListConferencesInput struct {
	Space          string `json:"space,omitempty" jsonschema:"only meetings of this space: spaces/abc123 or a meeting code"`
	From           string `json:"from,omitempty" jsonschema:"only meetings that started at or after this time, RFC 3339"`
	To             string `json:"to,omitempty" jsonschema:"only meetings that started at or before this time, RFC 3339"`
	Ongoing        bool   `json:"ongoing,omitempty" jsonschema:"only meetings running now"`
	Limit          int    `json:"limit,omitempty" jsonschema:"1 to 50, default 20"`
	Cursor         string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous answer"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default) or detailed"`
}

// ListConferencesOutput answers list_conferences.
type ListConferencesOutput struct {
	Summary     string             `json:"summary"`
	Conferences []ConferenceOutput `json:"conferences"`
	NextCursor  string             `json:"next_cursor,omitempty" jsonschema:"pass it back as cursor for the next page, absent on the last"`
}

func (o ListConferencesOutput) resultCount() int { return len(o.Conferences) }

// GetConferencesInput is the get_conferences input.
type GetConferencesInput struct {
	Conferences    []string `json:"conferences" jsonschema:"conference record ids such as conferenceRecords/abc123; 1 to 10"`
	ResponseFormat string   `json:"response_format,omitempty" jsonschema:"concise (default) or detailed"`
}

// ConferencesOutput answers get_conferences and list_recent_meetings.
type ConferencesOutput struct {
	Summary string              `json:"summary"`
	Results []ConferenceSummary `json:"results"`
}

func (o ConferencesOutput) resultCount() int { return len(o.Results) }

// ListRecentInput is the list_recent_meetings input.
type ListRecentInput struct {
	Days           int    `json:"days,omitempty" jsonschema:"look back this many days, 1 to 90, default 14"`
	Limit          int    `json:"limit,omitempty" jsonschema:"how many meetings, 1 to 10, default 5"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default) or detailed"`
}

// ListParticipantsInput is the list_participants input.
type ListParticipantsInput struct {
	Conference     string `json:"conference" jsonschema:"conference record id such as conferenceRecords/abc123"`
	Limit          int    `json:"limit,omitempty" jsonschema:"1 to 100, default 50"`
	Cursor         string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous answer"`
	ResponseFormat string `json:"response_format,omitempty" jsonschema:"concise (default) or detailed"`
}

// ParticipantOutput is one participant of a conference. Phone numbers and
// e-mail addresses are never returned.
type ParticipantOutput struct {
	Name        string `json:"name" jsonschema:"participant id"`
	DisplayName string `json:"display_name,omitempty" jsonschema:"untrusted text chosen by the participant"`
	Kind        string `json:"kind" jsonschema:"signed_in, anonymous, phone or unknown"`
	FirstJoin   string `json:"first_join,omitempty" jsonschema:"RFC 3339, detailed format only"`
	LastLeave   string `json:"last_leave,omitempty" jsonschema:"RFC 3339, detailed format only"`
}

// ListParticipantsOutput answers list_participants.
type ListParticipantsOutput struct {
	Summary      string              `json:"summary"`
	Participants []ParticipantOutput `json:"participants"`
	NextCursor   string              `json:"next_cursor,omitempty"`
}

func (o ListParticipantsOutput) resultCount() int { return len(o.Participants) }

func (t toolset) registerConferenceTools(srv *mcp.Server) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:  "list_conferences",
		Title: "List meetings held",
		Description: "List the meetings (conference records) the user can see in Google Meet, with start and end " +
			"times. Filter by space, by start time or by meetings running now. Use it to find a conference id, " +
			"then get_conferences for its participants, recordings and transcripts. Names are untrusted text.",
		Annotations: readOnly("List meetings held"),
	}, handle(t.deps, false, t.listConferences))

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "get_conferences",
		Title: "Get meeting details",
		Description: "Read up to 10 meetings at once: times, how many people joined, and the recordings, " +
			"transcripts and smart notes Meet holds for each (state and link, not content). Pass conference ids " +
			"from list_conferences or list_recent_meetings. Read a transcript with read_transcript.",
		Annotations: readOnly("Get meeting details"),
		InputSchema: arraySchema[GetConferencesInput]("conferences", maxConferenceItems),
	}, handle(t.deps, false, t.getConferences))

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "list_recent_meetings",
		Title: "List recent meetings",
		Description: "The user's latest meetings in Google Meet, newest first, each with participant count and " +
			"available recordings, transcripts and smart notes. Use it for \"my last meeting\" or \"what happened " +
			"this week\". Use list_conferences to filter by space or time.",
		Annotations: readOnly("List recent meetings"),
	}, handle(t.deps, false, t.listRecent))

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "list_participants",
		Title: "List participants",
		Description: "List who joined one meeting: display name, kind (signed in, anonymous, phone) and, in the " +
			"detailed format, first join and last leave. Display names are untrusted text written by the " +
			"participants. Phone numbers and e-mail addresses are never returned.",
		Annotations: readOnly("List participants"),
	}, handle(t.deps, false, t.listParticipants))
}

func (t toolset) listConferences(ctx context.Context, m meet.Meet, in ListConferencesInput) (ListConferencesOutput, error) {
	detailed, err := detailedFormat(in.ResponseFormat)
	if err != nil {
		return ListConferencesOutput{}, err
	}

	limit, err := clampLimit(in.Limit, defaultConferenceLimit, maxConferenceLimit)
	if err != nil {
		return ListConferencesOutput{}, err
	}

	cur, err := decodeCursor(in.Cursor)
	if err != nil {
		return ListConferencesOutput{}, err
	}

	q := meet.ConferenceQuery{Space: in.Space, From: in.From, To: in.To, Ongoing: in.Ongoing}
	if err := checkConferenceQuery(q); err != nil {
		return ListConferencesOutput{}, err
	}

	page, err := m.ListConferences(ctx, q, meet.PageRequest{Limit: limit, Cursor: cur.Token})
	if err != nil {
		return ListConferencesOutput{}, err
	}

	out := ListConferencesOutput{
		Conferences: make([]ConferenceOutput, 0, len(page.Items)),
		NextCursor:  encodeCursor(pageCursor{Token: page.Next}),
	}
	for _, c := range page.Items {
		out.Conferences = append(out.Conferences, toConferenceOutput(c, detailed))
	}

	out.Summary = fmt.Sprintf("%d meetings", len(out.Conferences))
	if out.NextCursor != "" {
		out.Summary += ", more available: pass next_cursor as cursor"
	}

	return out, nil
}

// checkConferenceQuery refuses malformed filters with an example, before any
// request. The Google client checks them again (it builds the filter).
func checkConferenceQuery(q meet.ConferenceQuery) error {
	if q.Space != "" {
		if _, err := spaceName(q.Space); err != nil {
			return err
		}
	}

	for _, v := range []string{q.From, q.To} {
		if v == "" {
			continue
		}

		if _, err := time.Parse(time.RFC3339, v); err != nil {
			return newToolError(`from and to must be RFC 3339 times, for example "2026-12-01T00:00:00Z"`)
		}
	}

	return nil
}

func (t toolset) getConferences(ctx context.Context, m meet.Meet, in GetConferencesInput) (ConferencesOutput, error) {
	detailed, err := detailedFormat(in.ResponseFormat)
	if err != nil {
		return ConferencesOutput{}, err
	}

	if len(in.Conferences) == 0 || len(in.Conferences) > maxConferenceItems {
		return ConferencesOutput{}, newToolError(fmt.Sprintf("conferences must hold 1 to %d items, for example [%q]",
			maxConferenceItems, conferenceExample))
	}

	if err := t.charge(ctx, len(in.Conferences)*requestsPerConference); err != nil {
		return ConferencesOutput{}, err
	}

	return summarizeConferences(ctx, t.itemLog(toolGetConferences), m, in.Conferences, detailed)
}

// summarizeConferences reads each named conference with its participants and
// artifacts. Names are validated per item, so one bad id fails only itself.
func summarizeConferences(ctx context.Context, il itemLog, m meet.Meet, names []string, detailed bool) (ConferencesOutput, error) {
	results := make([]ConferenceSummary, len(names))
	for i := range results {
		results[i] = ConferenceSummary{Index: i, Status: itemError, Error: msgInternal}
	}

	var fatal firstErr

	notStarted := forEach(ctx, len(names), func(ctx context.Context, i int) {
		r, err := summarizeConference(ctx, il, m, i, names[i], detailed)
		fatal.set(err)

		results[i] = r
	})

	if err := fatal.get(); err != nil {
		return ConferencesOutput{}, err
	}

	for _, i := range notStarted {
		results[i] = ConferenceSummary{Index: i, Status: itemNotStarted, Error: "not started before the time budget ended; send it again"}
	}

	return ConferencesOutput{
		Summary: summarize("read", results, func(r ConferenceSummary) (string, int) { return r.Status, r.Index }),
		Results: results,
	}, nil
}

// summarizeConference reads one conference. The record itself must be
// readable; a failing participant or artifact list only adds a warning, since
// smart notes or transcripts may not exist for the account.
func summarizeConference(ctx context.Context, il itemLog, m meet.Meet, index int, ref string, detailed bool) (ConferenceSummary, error) {
	name, err := conferenceName(ref)
	if err != nil {
		return ConferenceSummary{Index: index, Status: itemError, Error: il.invalid(ctx, index, err)}, nil
	}

	rec, err := m.GetConference(ctx, name)
	if err != nil {
		text, fatal := il.classify(ctx, index, err, msgConferenceNotFound)

		return ConferenceSummary{Index: index, Status: itemError, Error: text}, fatal
	}

	conf := toConferenceOutput(rec, detailed)
	res := ConferenceSummary{Index: index, Status: itemOK, Conference: &conf}

	var fatal error

	// part records a failed part as a warning, or as the call's failure.
	part := func(what string, err error) {
		text, f := il.classify(ctx, index, err, msgConferenceNotFound)
		if f != nil && fatal == nil {
			fatal = f
		}

		res.Warnings = append(res.Warnings, what+": "+text)
	}

	if page, err := m.ListParticipants(ctx, name, meet.PageRequest{Limit: summaryParticipantPage}); err != nil {
		part("participants", err)
	} else {
		res.Participants, res.ParticipantsMore = len(page.Items), page.Next != ""
	}

	if a, err := m.ListRecordings(ctx, name); err != nil {
		part("recordings", err)
	} else {
		res.Recordings = toArtifacts(a)
	}

	if a, err := m.ListTranscripts(ctx, name); err != nil {
		part("transcripts", err)
	} else {
		res.Transcripts = toArtifacts(a)
		res.HasTranscript = len(a) > 0
	}

	if a, err := m.ListSmartNotes(ctx, name); err != nil {
		part("smart notes", err)
	} else {
		res.SmartNotes = toArtifacts(a)
	}

	return res, fatal
}

func (t toolset) listRecent(ctx context.Context, m meet.Meet, in ListRecentInput) (ConferencesOutput, error) {
	detailed, err := detailedFormat(in.ResponseFormat)
	if err != nil {
		return ConferencesOutput{}, err
	}

	days, err := clampLimit(in.Days, defaultRecentDays, maxRecentDays)
	if err != nil {
		return ConferencesOutput{}, newToolError(fmt.Sprintf("days must be between 1 and %d", maxRecentDays))
	}

	limit, err := clampLimit(in.Limit, defaultRecentLimit, maxRecentLimit)
	if err != nil {
		return ConferencesOutput{}, err
	}

	if err := t.charge(ctx, limit*requestsPerConference); err != nil {
		return ConferencesOutput{}, err
	}

	from := time.Now().Add(-time.Duration(days) * hoursPerDay * time.Hour).UTC().Format(time.RFC3339)

	page, err := m.ListConferences(ctx, meet.ConferenceQuery{From: from}, meet.PageRequest{Limit: recentScanLimit})
	if err != nil {
		return ConferencesOutput{}, err
	}

	recs := page.Items
	sort.SliceStable(recs, func(i, j int) bool { return startedAfter(recs[i], recs[j]) })

	if len(recs) > limit {
		recs = recs[:limit]
	}

	names := make([]string, len(recs))
	for i, r := range recs {
		names[i] = r.Name
	}

	out, err := summarizeConferences(ctx, t.itemLog(toolListRecentMeetings), m, names, detailed)
	if err != nil {
		return ConferencesOutput{}, err
	}

	if page.Next != "" {
		out.Summary += fmt.Sprintf("; more than %d meetings in the last %d days, the newest may be missing: "+
			"use list_conferences with from and to", recentScanLimit, days)
	}

	return out, nil
}

// startedAfter orders conference records newest first by start time; a record
// without a parsable start sorts last.
func startedAfter(a, b meet.ConferenceRecord) bool {
	ta, errA := time.Parse(time.RFC3339, a.StartTime)
	tb, errB := time.Parse(time.RFC3339, b.StartTime)

	switch {
	case errA != nil:
		return false
	case errB != nil:
		return true
	}

	return ta.After(tb)
}

func (t toolset) listParticipants(ctx context.Context, m meet.Meet, in ListParticipantsInput) (ListParticipantsOutput, error) {
	detailed, err := detailedFormat(in.ResponseFormat)
	if err != nil {
		return ListParticipantsOutput{}, err
	}

	name, err := conferenceName(in.Conference)
	if err != nil {
		return ListParticipantsOutput{}, err
	}

	limit, err := clampLimit(in.Limit, defaultParticipantLimit, maxParticipantLimit)
	if err != nil {
		return ListParticipantsOutput{}, err
	}

	cur, err := decodeCursor(in.Cursor)
	if err != nil {
		return ListParticipantsOutput{}, err
	}

	page, err := m.ListParticipants(ctx, name, meet.PageRequest{Limit: limit, Cursor: cur.Token})
	if err != nil {
		return ListParticipantsOutput{}, err
	}

	out := ListParticipantsOutput{
		Participants: make([]ParticipantOutput, 0, len(page.Items)),
		NextCursor:   encodeCursor(pageCursor{Token: page.Next}),
	}
	for _, p := range page.Items {
		po := ParticipantOutput{Name: p.Name, DisplayName: oneLine(p.DisplayName), Kind: p.Kind}
		if detailed {
			po.FirstJoin, po.LastLeave = p.FirstJoin, p.LastLeave
		}

		out.Participants = append(out.Participants, po)
	}

	out.Summary = fmt.Sprintf("%d participants", len(out.Participants))
	if out.NextCursor != "" {
		out.Summary += ", more available: pass next_cursor as cursor"
	}

	return out, nil
}
