package google

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	gdrive "google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	gmeet "google.golang.org/api/meet/v2"

	"github.com/samber/google-meet-mcp/internal/meet"
)

const (
	// defaultRetryAfter is used when Google sends 429 without Retry-After.
	defaultRetryAfter = 30 * time.Second
	// retryAfterHeader carries Google's back-off hint on 429.
	retryAfterHeader = "Retry-After"

	// statusNoResponse is the status reported for a call that got no HTTP
	// response.
	statusNoResponse = 0

	// Meet and Drive API operation names, used in errors and as the metrics
	// method label. Add one per upstream call.
	opGetSpace            = "get space"
	opListConferences     = "list conferences"
	opGetConference       = "get conference"
	opListParticipants    = "list participants"
	opListRecordings      = "list recordings"
	opListTranscripts     = "list transcripts"
	opListSmartNotes      = "list smart notes"
	opListTranscriptLines = "list transcript entries"
	opExportDocument      = "export document"

	// filterTimeLayout is the timestamp layout of conferenceRecords.list
	// filters, in UTC.
	filterTimeLayout = "2006-01-02T15:04:05.000Z"
	// docMIMEType is the format a Google Doc is exported to.
	docMIMEType = "text/plain"
)

// Shapes allowed inside a conferenceRecords.list filter. A value outside them
// is refused before any request, so no caller text can add a clause.
var (
	filterSpaceRe = regexp.MustCompile(`^spaces/[A-Za-z0-9_-]+$`)
	filterCodeRe  = regexp.MustCompile(`^[a-z]{3}-[a-z]{4}-[a-z]{3}$`)
	// driveFileIDRe is the shape of a Drive file id.
	driveFileIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{10,100}$`)
)

// CallHook observes one Meet API call: its method (the operation name),
// HTTP status (0 without a response) and duration. ctx is the caller's.
type CallHook func(ctx context.Context, method string, code int, d time.Duration)

// meetClient implements meet.Meet for one user.
type meetClient struct {
	svc *gmeet.Service
	// drive reads the text of Docs files created by Meet.
	drive  *gdrive.Service
	userID string
	// onCall observes every Meet API call; nil disables it.
	onCall CallHook
	// tokens is the client's token source, refreshed on a Meet API 401.
	tokens *clientTokenSource
}

var _ meet.Meet = (*meetClient)(nil)

// GetSpace reads one meeting space.
func (m *meetClient) GetSpace(ctx context.Context, name string) (meet.Space, error) {
	space, err := retryRead(ctx, m, opGetSpace, func() (*gmeet.Space, error) {
		return m.svc.Spaces.Get(name).Context(ctx).Do()
	})
	if err != nil {
		return meet.Space{}, err
	}

	return fromSpace(space), nil
}

// ListConferences lists conference records, one page.
func (m *meetClient) ListConferences(ctx context.Context, q meet.ConferenceQuery, req meet.PageRequest) (meet.Page[meet.ConferenceRecord], error) {
	filter, err := conferenceFilter(q)
	if err != nil {
		return meet.Page[meet.ConferenceRecord]{}, err
	}

	resp, err := retryRead(ctx, m, opListConferences, func() (*gmeet.ListConferenceRecordsResponse, error) {
		call := m.svc.ConferenceRecords.List().PageSize(int64(req.Limit)).PageToken(req.Cursor).Context(ctx)
		if filter != "" {
			call = call.Filter(filter)
		}

		return call.Do()
	})
	if err != nil {
		return meet.Page[meet.ConferenceRecord]{}, err
	}

	items := make([]meet.ConferenceRecord, 0, len(resp.ConferenceRecords))
	for _, c := range resp.ConferenceRecords {
		items = append(items, fromConference(c))
	}

	return meet.Page[meet.ConferenceRecord]{Items: items, Next: resp.NextPageToken}, nil
}

// conferenceFilter builds the filter of conferenceRecords.list from fixed
// fields. Every value is checked against a strict shape or reformatted from a
// parsed time; none is concatenated as received.
func conferenceFilter(q meet.ConferenceQuery) (string, error) {
	var clauses []string

	switch {
	case q.Space == "":
	case filterSpaceRe.MatchString(q.Space):
		clauses = append(clauses, `space.name = "`+q.Space+`"`)
	case filterCodeRe.MatchString(q.Space):
		clauses = append(clauses, `space.meeting_code = "`+q.Space+`"`)
	default:
		return "", fmt.Errorf("conference filter: space: %w", meet.ErrInvalidArgument)
	}

	for _, b := range []struct{ value, op string }{{q.From, ">="}, {q.To, "<="}} {
		if b.value == "" {
			continue
		}

		t, err := time.Parse(time.RFC3339, b.value)
		if err != nil {
			return "", fmt.Errorf("conference filter: time: %w", meet.ErrInvalidArgument)
		}

		clauses = append(clauses, "start_time"+b.op+`"`+t.UTC().Format(filterTimeLayout)+`"`)
	}

	if q.Ongoing {
		clauses = append(clauses, "end_time IS NULL")
	}

	return strings.Join(clauses, " AND "), nil
}

// GetConference reads one conference record.
func (m *meetClient) GetConference(ctx context.Context, name string) (meet.ConferenceRecord, error) {
	c, err := retryRead(ctx, m, opGetConference, func() (*gmeet.ConferenceRecord, error) {
		return m.svc.ConferenceRecords.Get(name).Context(ctx).Do()
	})
	if err != nil {
		return meet.ConferenceRecord{}, err
	}

	return fromConference(c), nil
}

func fromConference(c *gmeet.ConferenceRecord) meet.ConferenceRecord {
	return meet.ConferenceRecord{
		Name: c.Name, Space: c.Space, StartTime: c.StartTime, EndTime: c.EndTime, ExpireTime: c.ExpireTime,
	}
}

// ListParticipants lists the participants of a conference, one page.
func (m *meetClient) ListParticipants(ctx context.Context, conference string, req meet.PageRequest) (meet.Page[meet.Participant], error) {
	resp, err := retryRead(ctx, m, opListParticipants, func() (*gmeet.ListParticipantsResponse, error) {
		return m.svc.ConferenceRecords.Participants.List(conference).PageSize(int64(req.Limit)).
			PageToken(req.Cursor).Context(ctx).Do()
	})
	if err != nil {
		return meet.Page[meet.Participant]{}, err
	}

	items := make([]meet.Participant, 0, len(resp.Participants))
	for _, p := range resp.Participants {
		items = append(items, fromParticipant(p))
	}

	return meet.Page[meet.Participant]{Items: items, Next: resp.NextPageToken}, nil
}

func fromParticipant(p *gmeet.Participant) meet.Participant {
	out := meet.Participant{
		Name: p.Name, Kind: meet.ParticipantUnknown, FirstJoin: p.EarliestStartTime, LastLeave: p.LatestEndTime,
	}

	switch {
	case p.SignedinUser != nil:
		out.Kind, out.DisplayName = meet.ParticipantSignedIn, p.SignedinUser.DisplayName
	case p.AnonymousUser != nil:
		out.Kind, out.DisplayName = meet.ParticipantAnonymous, p.AnonymousUser.DisplayName
	case p.PhoneUser != nil:
		out.Kind, out.DisplayName = meet.ParticipantPhone, p.PhoneUser.DisplayName
	}

	return out
}

// listArtifacts runs one artifact list call with the read retry policy and
// maps its items; the three artifact kinds differ only in the call, the item
// slice and the mapping.
func listArtifacts[R, T any](ctx context.Context, m *meetClient, op string, call func() (R, error), items func(R) []T, conv func(T) meet.Artifact) ([]meet.Artifact, error) {
	resp, err := retryRead(ctx, m, op, call)
	if err != nil {
		return nil, err
	}

	list := items(resp)

	out := make([]meet.Artifact, 0, len(list))
	for _, it := range list {
		out = append(out, conv(it))
	}

	return out, nil
}

// ListRecordings lists the recordings of a conference.
func (m *meetClient) ListRecordings(ctx context.Context, conference string) ([]meet.Artifact, error) {
	call := func() (*gmeet.ListRecordingsResponse, error) {
		return m.svc.ConferenceRecords.Recordings.List(conference).PageSize(meet.MaxArtifacts).Context(ctx).Do()
	}

	return listArtifacts(ctx, m, opListRecordings, call, recordingsOf, fromRecording)
}

// ListTranscripts lists the transcripts of a conference.
func (m *meetClient) ListTranscripts(ctx context.Context, conference string) ([]meet.Artifact, error) {
	call := func() (*gmeet.ListTranscriptsResponse, error) {
		return m.svc.ConferenceRecords.Transcripts.List(conference).PageSize(meet.MaxArtifacts).Context(ctx).Do()
	}

	return listArtifacts(ctx, m, opListTranscripts, call, transcriptsOf, fromTranscript)
}

// ListSmartNotes lists the smart notes of a conference.
func (m *meetClient) ListSmartNotes(ctx context.Context, conference string) ([]meet.Artifact, error) {
	call := func() (*gmeet.ListSmartNotesResponse, error) {
		return m.svc.ConferenceRecords.SmartNotes.List(conference).PageSize(meet.MaxArtifacts).Context(ctx).Do()
	}

	return listArtifacts(ctx, m, opListSmartNotes, call, smartNotesOf, fromSmartNote)
}

func recordingsOf(r *gmeet.ListRecordingsResponse) []*gmeet.Recording { return r.Recordings }

func transcriptsOf(r *gmeet.ListTranscriptsResponse) []*gmeet.Transcript { return r.Transcripts }

func smartNotesOf(r *gmeet.ListSmartNotesResponse) []*gmeet.SmartNote { return r.SmartNotes }

// fromRecording maps a recording; its file is a Drive video, returned as an
// id and link only, never downloaded.
func fromRecording(r *gmeet.Recording) meet.Artifact {
	a := meet.Artifact{Name: r.Name, State: r.State, StartTime: r.StartTime, EndTime: r.EndTime}
	if r.DriveDestination != nil {
		a.FileID, a.ViewURL = r.DriveDestination.File, r.DriveDestination.ExportUri
	}

	return a
}

// fromTranscript maps a transcript; its Doc is what read_meeting_document exports.
func fromTranscript(t *gmeet.Transcript) meet.Artifact {
	a := meet.Artifact{Name: t.Name, State: t.State, StartTime: t.StartTime, EndTime: t.EndTime}
	if t.DocsDestination != nil {
		a.FileID, a.ViewURL = t.DocsDestination.Document, t.DocsDestination.ExportUri
	}

	return a
}

// fromSmartNote maps a smart note; its Doc is what read_meeting_document exports.
func fromSmartNote(n *gmeet.SmartNote) meet.Artifact {
	a := meet.Artifact{Name: n.Name, State: n.State, StartTime: n.StartTime, EndTime: n.EndTime}
	if n.DocsDestination != nil {
		a.FileID, a.ViewURL = n.DocsDestination.Document, n.DocsDestination.ExportUri
	}

	return a
}

// ListTranscriptEntries lists the spoken passages of a transcript, one page.
func (m *meetClient) ListTranscriptEntries(ctx context.Context, transcript string, req meet.PageRequest) (meet.Page[meet.TranscriptEntry], error) {
	resp, err := retryRead(ctx, m, opListTranscriptLines, func() (*gmeet.ListTranscriptEntriesResponse, error) {
		return m.svc.ConferenceRecords.Transcripts.Entries.List(transcript).PageSize(int64(req.Limit)).
			PageToken(req.Cursor).Context(ctx).Do()
	})
	if err != nil {
		return meet.Page[meet.TranscriptEntry]{}, err
	}

	items := make([]meet.TranscriptEntry, 0, len(resp.TranscriptEntries))
	for _, e := range resp.TranscriptEntries {
		items = append(items, meet.TranscriptEntry{
			Name: e.Name, Participant: e.Participant, Text: e.Text, Language: e.LanguageCode,
			StartTime: e.StartTime, EndTime: e.EndTime,
		})
	}

	return meet.Page[meet.TranscriptEntry]{Items: items, Next: resp.NextPageToken}, nil
}

// ExportDocument exports one Google Doc as plain text, reading at most
// maxBytes. A cut stops at a UTF-8 boundary. The only Drive call is
// files.export of a Doc as text/plain (the generated client adds alt=media to
// stream that export): no files.get download of a recording exists here.
func (m *meetClient) ExportDocument(ctx context.Context, docID string, maxBytes int) (meet.Document, error) {
	if !driveFileIDRe.MatchString(docID) {
		return meet.Document{}, fmt.Errorf("export document: id: %w", meet.ErrInvalidArgument)
	}

	if m.drive == nil {
		return meet.Document{}, meet.ErrDriveAccess
	}

	doc, err := retryRead(ctx, m, opExportDocument, func() (meet.Document, error) {
		resp, err := m.drive.Files.Export(docID, docMIMEType).Context(ctx).Download()
		if err != nil {
			return meet.Document{}, err
		}
		defer func() { _ = resp.Body.Close() }()

		// One byte more than the bound tells a cut from an exact fit.
		b, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
		if err != nil {
			return meet.Document{}, err
		}

		return cutDocument(b, maxBytes), nil
	})
	if err != nil {
		if us, ok := errors.AsType[meet.UpstreamStatusError](err); ok && us.Status == http.StatusForbidden {
			return meet.Document{}, meet.ErrDriveAccess
		}

		return meet.Document{}, err
	}

	return doc, nil
}

// cutDocument turns the bytes read (at most limit+1) into a Document, cutting
// at a rune boundary when they exceed limit.
func cutDocument(b []byte, limit int) meet.Document {
	if len(b) <= limit {
		return meet.Document{Text: strings.ToValidUTF8(string(b), "")}
	}

	b = b[:limit]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}

	return meet.Document{Text: string(b), Truncated: true}
}

// fromSpace maps a Meet API space to a meet.Space.
func fromSpace(s *gmeet.Space) meet.Space {
	out := meet.Space{Name: s.Name, MeetingCode: s.MeetingCode, MeetingURI: s.MeetingUri}

	if s.Config != nil {
		out.AccessType = s.Config.AccessType
		out.EntryPointAccess = s.Config.EntryPointAccess
	}

	if s.ActiveConference != nil {
		out.ActiveConference = s.ActiveConference.ConferenceRecord
	}

	return out
}

// retryRead runs an idempotent read, retrying it once on a Google 5xx.
// Each attempt is observed separately.
func retryRead[T any](ctx context.Context, m *meetClient, op string, call func() (T, error)) (T, error) {
	v, err := authed(ctx, m, op, call)

	var gerr *googleapi.Error
	if errors.As(err, &gerr) && gerr.Code >= http.StatusInternalServerError && ctx.Err() == nil {
		v, err = authed(ctx, m, op, call)
	}

	if err != nil {
		var zero T
		return zero, mapError(op, err)
	}

	return v, nil
}

// authed runs one Meet API call and, when Google answers 401, refreshes
// the user's token and runs the call once more. A revoked grant makes that
// refresh fail with invalid_grant, which deletes the user, so the user's data
// goes the next time they use the connector after revoking access. Google
// applies nothing on a 401, so repeating a write here cannot apply it twice.
// A second 401 is returned as is: the grant may still be live.
func authed[T any](ctx context.Context, m *meetClient, op string, call func() (T, error)) (T, error) {
	v, err := observe(ctx, m, op, call)
	if callStatus(err) != http.StatusUnauthorized || m.tokens == nil || ctx.Err() != nil {
		return v, err
	}

	if ferr := m.tokens.forceRefresh(); ferr != nil {
		var zero T
		return zero, ferr
	}

	return observe(ctx, m, op, call)
}

// observe runs one Meet API call and reports its method, HTTP status and
// duration to m.onCall.
func observe[T any](ctx context.Context, m *meetClient, method string, call func() (T, error)) (T, error) {
	start := time.Now()

	v, err := call()
	if m.onCall != nil {
		m.onCall(ctx, method, callStatus(err), time.Since(start))
	}

	return v, err
}

// callStatus is the HTTP status of a finished call: Google's code on an API
// error, 0 when no response arrived (transport error, token refresh failure).
// The Meet client turns every non-2xx answer into a *googleapi.Error, so a
// nil error means 200.
func callStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}

	if gerr, ok := errors.AsType[*googleapi.Error](err); ok {
		return gerr.Code
	}

	return statusNoResponse
}

// mapError converts a Meet API error to the meet errors. Messages never carry
// Google's response body or the request URL.
func mapError(op string, err error) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, meet.ErrUpstreamAuth) {
		return meet.ErrUpstreamAuth
	}

	if gerr, ok := errors.AsType[*googleapi.Error](err); ok {
		switch gerr.Code {
		case http.StatusUnauthorized:
			return meet.ErrUpstreamAuth
		case http.StatusNotFound:
			return meet.ErrNotFound
		case http.StatusTooManyRequests:
			return meet.RateLimitedError{RetryAfter: retryAfter(gerr.Header)}
		case http.StatusBadRequest:
			return fmt.Errorf("meet %s: google returned HTTP %d: %w", op, gerr.Code, meet.ErrInvalidArgument)
		}

		return meet.UpstreamStatusError{Op: op, Status: gerr.Code}
	}

	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("meet %s: %w", op, context.Canceled)
	}

	if cause := transportCause(err); cause != nil {
		return meet.UnreachableError{Op: op, Err: cause}
	}

	if uerr, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("meet %s: %w", op, uerr.Err)
	}

	return fmt.Errorf("meet %s: %w", op, err)
}

// errNoAnswer stands for a call that timed out or whose connection dropped
// before Google answered.
var errNoAnswer = errors.New("no answer before the connection closed or timed out")

// transportCause returns the reason a call got no answer from Google: a
// network failure, or a token refresh refused at shutdown (the call never
// left, and a retry reaches the next process). It is nil when err is
// something else. The result never wraps a *url.Error, whose text holds the
// request URL.
func transportCause(err error) error {
	var (
		dnsErr *net.DNSError
		opErr  *net.OpError
		uerr   *url.Error
	)
	switch {
	case errors.Is(err, ErrShuttingDown):
		return ErrShuttingDown
	case errors.As(err, &dnsErr):
		return dnsErr
	case errors.As(err, &opErr):
		return opErr
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %w", errNoAnswer, context.DeadlineExceeded)
	case errors.As(err, &uerr) && (uerr.Timeout() || errors.Is(uerr.Err, io.EOF) || errors.Is(uerr.Err, io.ErrUnexpectedEOF)):
		return errNoAnswer
	}

	return nil
}

// retryAfter parses Retry-After as seconds or an HTTP date.
func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get(retryAfterHeader))
	if v == "" {
		return defaultRetryAfter
	}

	if s, err := strconv.Atoi(v); err == nil && s > 0 {
		return time.Duration(s) * time.Second
	}

	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}

	return defaultRetryAfter
}
