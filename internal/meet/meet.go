// Package meet is the domain model of google-meet-mcp: the Meet interface the
// tools call, its types, and the typed errors the tools map for the assistant.
// It knows nothing of HTTP or of the Google client library.
package meet

import "context"

// Space is a Google Meet meeting space: the persistent room behind a meeting
// link, not one meeting held in it.
type Space struct {
	// Name is the resource name, "spaces/{id}".
	Name string
	// MeetingCode is the code in the link, such as "abc-mnop-xyz".
	MeetingCode string
	// MeetingURI is the link that joins the space.
	MeetingURI string
	// AccessType says who can join without knocking: OPEN, TRUSTED or RESTRICTED.
	AccessType string
	// EntryPointAccess says which entry points can join: ALL or CREATOR_APP_ONLY.
	EntryPointAccess string
	// ActiveConference is the conference record of the meeting running in the
	// space now ("conferenceRecords/{id}"), empty when none runs.
	ActiveConference string
}

// Meet is the Google Meet REST API as one user: every method acts with that
// user's own Google grant. Add the methods of a new tool here, then implement
// them in internal/google.
type Meet interface {
	// GetSpace reads one meeting space by resource name ("spaces/abc") or by
	// meeting code ("abc-mnop-xyz"). Google answers ErrNotFound for a space
	// the user cannot see.
	GetSpace(ctx context.Context, name string) (Space, error)
	// ListConferences lists conference records matching q, one page.
	ListConferences(ctx context.Context, q ConferenceQuery, req PageRequest) (Page[ConferenceRecord], error)
	// GetConference reads one conference record by resource name.
	GetConference(ctx context.Context, name string) (ConferenceRecord, error)
	// ListParticipants lists the participants of a conference, one page.
	ListParticipants(ctx context.Context, conference string, req PageRequest) (Page[Participant], error)
	// ListRecordings, ListTranscripts and ListSmartNotes list the artifacts
	// of a conference (at most MaxArtifacts of each).
	ListRecordings(ctx context.Context, conference string) ([]Artifact, error)
	ListTranscripts(ctx context.Context, conference string) ([]Artifact, error)
	ListSmartNotes(ctx context.Context, conference string) ([]Artifact, error)
	// ListTranscriptEntries lists the spoken passages of a transcript in
	// order, one page.
	ListTranscriptEntries(ctx context.Context, transcript string, req PageRequest) (Page[TranscriptEntry], error)
	// ExportDocument exports one Google Doc as plain text, reading at most
	// maxBytes of it. The id must come from a Meet artifact, never from a
	// caller. Google answers ErrDriveAccess without the Drive permission.
	ExportDocument(ctx context.Context, docID string, maxBytes int) (Document, error)
}

// MaxArtifacts bounds how many recordings, transcripts or smart notes of one
// conference are listed: a conference holds a handful, and one page of this
// size covers it.
const MaxArtifacts = 20

// PageRequest asks for one page of a list: at most Limit items, after the
// opaque Cursor a previous page returned (empty for the first page).
type PageRequest struct {
	Limit  int
	Cursor string
}

// Page is one page of a list. Next is the opaque cursor of the following
// page, empty on the last one.
type Page[T any] struct {
	Items []T
	Next  string
}

// ConferenceQuery filters conference records. Zero fields filter nothing.
type ConferenceQuery struct {
	// Space is a space resource name ("spaces/abc") or a meeting code.
	Space string
	// From and To bound the start time, RFC 3339.
	From, To string
	// Ongoing keeps only the conferences that have not ended.
	Ongoing bool
}

// ConferenceRecord is one run of a meeting in a space. Times are RFC 3339.
type ConferenceRecord struct {
	// Name is the resource name, "conferenceRecords/{id}".
	Name string
	// Space is the resource name of the space the meeting ran in.
	Space      string
	StartTime  string
	EndTime    string
	ExpireTime string
}

// Participant is a person or device that joined a conference.
type Participant struct {
	// Name is the resource name, "conferenceRecords/{c}/participants/{p}".
	Name string
	// Kind is one of ParticipantSignedIn, ParticipantAnonymous, ParticipantPhone.
	Kind        string
	DisplayName string
	// FirstJoin and LastLeave are RFC 3339.
	FirstJoin, LastLeave string
}

// Participant kinds.
const (
	ParticipantSignedIn  = "signed_in"
	ParticipantAnonymous = "anonymous"
	ParticipantPhone     = "phone"
	ParticipantUnknown   = "unknown"
)

// Artifact is a recording, a transcript or a set of smart notes of a
// conference: metadata and where Google saved the file. The content is never
// part of it.
type Artifact struct {
	// Name is the resource name.
	Name string
	// State is STARTED, ENDED or FILE_GENERATED.
	State     string
	StartTime string
	EndTime   string
	// FileID is the Drive file id (recording) or Docs document id
	// (transcript, smart notes) of the saved file, empty until generated.
	FileID string
	// ViewURL is the browser link to the saved file.
	ViewURL string
}

// TranscriptEntry is one spoken passage of a transcript.
type TranscriptEntry struct {
	// Name is the resource name, "{transcript}/entries/{e}".
	Name string
	// Participant is the speaker's participant resource name.
	Participant string
	Text        string
	Language    string
	StartTime   string
	EndTime     string
}

// Document is the text of an exported Docs file. Truncated is set when the
// file was longer than the read bound.
type Document struct {
	Text      string
	Truncated bool
}
