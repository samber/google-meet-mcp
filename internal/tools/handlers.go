package tools

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/samber/google-meet-mcp/internal/meet"
)

const (
	// spaceExample shows the meeting space resource name shape in errors.
	spaceExample = "spaces/abc123"
	// meetingCodeExample shows the meeting code shape in errors.
	meetingCodeExample = "abc-mnop-xyz"
	// spacePrefix starts every meeting space resource name.
	spacePrefix = "spaces/"
)

// spaceResourceRe and meetingCodeRe are the only shapes passed to Google as a
// space name. Anything else (query strings, dot segments, other collections)
// could address another resource or alter the request path.
var (
	spaceResourceRe = regexp.MustCompile(`^spaces/[A-Za-z0-9_-]+$`)
	meetingCodeRe   = regexp.MustCompile(`^[a-z]{3}-[a-z]{4}-[a-z]{3}$`)
)

// maxSpaceItems bounds get_meeting_spaces: Meet has no batch get, so each
// item is one request, and 20 stay far under Google's read quota.
const maxSpaceItems = 20

// GetSpacesInput is the get_meeting_spaces input.
type GetSpacesInput struct {
	Spaces []string `json:"spaces" jsonschema:"meeting space ids such as spaces/abc123, or meeting codes from Meet links such as abc-mnop-xyz; 1 to 20"`
}

// SpaceOutput is a meeting space as the assistant sees it.
type SpaceOutput struct {
	Name             string `json:"name" jsonschema:"space id, spaces/{id}"`
	MeetingCode      string `json:"meeting_code,omitempty" jsonschema:"code in the meeting link"`
	MeetingURI       string `json:"meeting_uri,omitempty" jsonschema:"link that joins the space"`
	AccessType       string `json:"access_type,omitempty" jsonschema:"who joins without knocking: OPEN, TRUSTED or RESTRICTED"`
	EntryPointAccess string `json:"entry_point_access,omitempty" jsonschema:"entry points allowed to join: ALL or CREATOR_APP_ONLY"`
	ActiveConference string `json:"active_conference,omitempty" jsonschema:"conference record of the meeting running now, absent when none runs"`
}

// SpaceResult is the outcome of one requested space.
type SpaceResult struct {
	Index  int          `json:"index" jsonschema:"position of the item in the request, from 0"`
	Status string       `json:"status" jsonschema:"ok, error or not_started"`
	Space  *SpaceOutput `json:"space,omitempty"`
	Error  string       `json:"error,omitempty" jsonschema:"why the item failed, with an example input when the id was malformed"`
}

// GetSpacesOutput answers get_meeting_spaces: one result per input item.
type GetSpacesOutput struct {
	Summary string        `json:"summary" jsonschema:"one line, for example 2 read, 1 failed: item 1"`
	Results []SpaceResult `json:"results"`
}

func (o GetSpacesOutput) resultCount() int { return len(o.Results) }

// Every tool declares its hints explicitly: the directories reject tools with
// a missing title, and OpenAI requires readOnlyHint, destructiveHint and
// openWorldHint to be set. openWorldHint is false because each tool acts on
// one bounded private account, the caller's Google Meet.
var hintFalse = false

func readOnly(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, DestructiveHint: &hintFalse, OpenWorldHint: &hintFalse}
}

// registerTools adds every tool to srv.
func registerTools(srv *mcp.Server, deps Deps) {
	t := toolset{deps: deps}

	mcp.AddTool(srv, &mcp.Tool{
		Name:  "get_meeting_spaces",
		Title: "Get meeting spaces",
		Description: "Read up to 20 Google Meet meeting spaces at once: link, meeting code, who can join without " +
			"knocking and whether a meeting is running in each now. Pass space ids (spaces/abc123) or the " +
			"meeting codes of Meet links (abc-mnop-xyz). A space is the room behind a link, not one meeting " +
			"held in it: use list_conferences for the meetings held.",
		Annotations: readOnly("Get meeting spaces"),
		InputSchema: arraySchema[GetSpacesInput]("spaces", maxSpaceItems),
	}, handle(deps, false, t.getSpaces))

	t.registerConferenceTools(srv)
	t.registerRecapTool(srv)
	t.registerTranscriptTools(srv)
	t.registerSearchMeetingsTool(srv)
	t.registerDocumentTools(srv)
}

func (t toolset) getSpaces(ctx context.Context, m meet.Meet, in GetSpacesInput) (GetSpacesOutput, error) {
	if len(in.Spaces) == 0 || len(in.Spaces) > maxSpaceItems {
		return GetSpacesOutput{}, newToolError(fmt.Sprintf("spaces must hold 1 to %d items, for example [%q, %q]",
			maxSpaceItems, spaceExample, meetingCodeExample))
	}

	if err := t.charge(ctx, len(in.Spaces)); err != nil {
		return GetSpacesOutput{}, err
	}

	results := make([]SpaceResult, len(in.Spaces))
	for i := range results {
		results[i] = SpaceResult{Index: i, Status: itemError, Error: msgInternal}
	}

	var fatal firstErr

	notStarted := forEach(ctx, len(in.Spaces), func(ctx context.Context, i int) {
		r, err := readSpace(ctx, t.itemLog(toolGetMeetingSpaces), m, i, in.Spaces[i])
		fatal.set(err)

		results[i] = r
	})

	if err := fatal.get(); err != nil {
		return GetSpacesOutput{}, err
	}

	for _, i := range notStarted {
		results[i] = SpaceResult{Index: i, Status: itemNotStarted, Error: "not started before the time budget ended; send it again"}
	}

	return GetSpacesOutput{Summary: summarize("read", results, func(r SpaceResult) (string, int) { return r.Status, r.Index }), Results: results}, nil
}

// readSpace reads one space. A failure of the item is in its result; a
// failure of the whole call (see classify) is the returned error.
func readSpace(ctx context.Context, il itemLog, m meet.Meet, index int, ref string) (SpaceResult, error) {
	name, err := spaceName(ref)
	if err != nil {
		return SpaceResult{Index: index, Status: itemError, Error: il.invalid(ctx, index, err)}, nil
	}

	s, err := m.GetSpace(ctx, name)
	if err != nil {
		text, fatal := il.classify(ctx, index, err, msgSpaceNotFound)

		return SpaceResult{Index: index, Status: itemError, Error: text}, fatal
	}

	out := toSpaceOutput(s)

	return SpaceResult{Index: index, Status: itemOK, Space: &out}, nil
}

// summarize builds the one-line summary of a batch: "2 read, 1 failed: item 1".
func summarize[R any](verb string, results []R, key func(R) (status string, index int)) string {
	var (
		ok     int
		failed []string
		notRun []string
	)

	for _, r := range results {
		status, index := key(r)

		switch status {
		case itemOK:
			ok++
		case itemNotStarted:
			notRun = append(notRun, strconv.Itoa(index))
		default:
			failed = append(failed, strconv.Itoa(index))
		}
	}

	parts := []string{fmt.Sprintf("%d %s", ok, verb)}
	if len(failed) > 0 {
		parts = append(parts, fmt.Sprintf("%d failed: item %s", len(failed), strings.Join(failed, ", ")))
	}

	if len(notRun) > 0 {
		parts = append(parts, fmt.Sprintf("%d not started: item %s", len(notRun), strings.Join(notRun, ", ")))
	}

	return strings.Join(parts, ", ")
}

// spaceName validates a caller's space reference and returns the resource
// name sent to Google: a space id as is, a meeting code behind spacePrefix.
func spaceName(ref string) (string, error) {
	switch {
	case spaceResourceRe.MatchString(ref):
		return ref, nil
	case meetingCodeRe.MatchString(ref):
		return spacePrefix + ref, nil
	}

	return "", newToolError(fmt.Sprintf("space must look like %q or %q", spaceExample, meetingCodeExample))
}

func toSpaceOutput(s meet.Space) SpaceOutput {
	return SpaceOutput{
		Name: s.Name, MeetingCode: s.MeetingCode, MeetingURI: s.MeetingURI,
		AccessType: s.AccessType, EntryPointAccess: s.EntryPointAccess, ActiveConference: s.ActiveConference,
	}
}
