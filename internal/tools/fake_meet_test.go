package tools

import (
	"context"
	"fmt"
	"strconv"

	"github.com/samber/google-meet-mcp/internal/meet"
)

// call records a method and returns the error forced for it, if any.
func (f *fakeMeet) call(method string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, method)

	return f.errs[method]
}

// pageOf cuts items at the offset the request's cursor names. Cursors are the
// decimal offset of the next item, so a page boundary is easy to assert.
func pageOf[T any](items []T, req meet.PageRequest) (meet.Page[T], error) {
	start := 0

	if req.Cursor != "" {
		n, err := strconv.Atoi(req.Cursor)
		if err != nil {
			return meet.Page[T]{}, fmt.Errorf("fake cursor %q: %w", req.Cursor, meet.ErrInvalidArgument)
		}

		start = n
	}

	start = min(start, len(items))
	end := min(start+req.Limit, len(items))

	page := meet.Page[T]{Items: items[start:end]}
	if end < len(items) {
		page.Next = strconv.Itoa(end)
	}

	return page, nil
}

func (f *fakeMeet) ListConferences(_ context.Context, q meet.ConferenceQuery, req meet.PageRequest) (meet.Page[meet.ConferenceRecord], error) {
	if err := f.call("ListConferences"); err != nil {
		return meet.Page[meet.ConferenceRecord]{}, err
	}

	f.mu.Lock()
	f.lastQuery = q
	items := append([]meet.ConferenceRecord(nil), f.conferences...)
	f.mu.Unlock()

	return pageOf(items, req)
}

func (f *fakeMeet) GetConference(_ context.Context, name string) (meet.ConferenceRecord, error) {
	if err := f.call("GetConference"); err != nil {
		return meet.ConferenceRecord{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	for _, c := range f.conferences {
		if c.Name == name {
			return c, nil
		}
	}

	return meet.ConferenceRecord{}, meet.ErrNotFound
}

func (f *fakeMeet) ListParticipants(_ context.Context, conference string, req meet.PageRequest) (meet.Page[meet.Participant], error) {
	if err := f.call("ListParticipants"); err != nil {
		return meet.Page[meet.Participant]{}, err
	}

	f.mu.Lock()
	items := append([]meet.Participant(nil), f.participants[conference]...)
	f.mu.Unlock()

	return pageOf(items, req)
}

// artifacts returns the artifacts of a conference from one of the fake's maps.
func (f *fakeMeet) artifacts(method string, byConference map[string][]meet.Artifact, conference string) ([]meet.Artifact, error) {
	if err := f.call(method); err != nil {
		return nil, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]meet.Artifact(nil), byConference[conference]...), nil
}

func (f *fakeMeet) ListRecordings(_ context.Context, conference string) ([]meet.Artifact, error) {
	return f.artifacts("ListRecordings", f.recordings, conference)
}

func (f *fakeMeet) ListTranscripts(_ context.Context, conference string) ([]meet.Artifact, error) {
	return f.artifacts("ListTranscripts", f.transcripts, conference)
}

func (f *fakeMeet) ListSmartNotes(_ context.Context, conference string) ([]meet.Artifact, error) {
	return f.artifacts("ListSmartNotes", f.smartNotes, conference)
}

func (f *fakeMeet) ListTranscriptEntries(_ context.Context, transcript string, req meet.PageRequest) (meet.Page[meet.TranscriptEntry], error) {
	if err := f.call("ListTranscriptEntries"); err != nil {
		return meet.Page[meet.TranscriptEntry]{}, err
	}

	f.mu.Lock()
	items, ok := f.entries[transcript]
	items = append([]meet.TranscriptEntry(nil), items...)
	f.mu.Unlock()

	if !ok {
		return meet.Page[meet.TranscriptEntry]{}, meet.ErrNotFound
	}

	return pageOf(items, req)
}

func (f *fakeMeet) ExportDocument(_ context.Context, docID string, maxBytes int) (meet.Document, error) {
	if err := f.call("ExportDocument"); err != nil {
		return meet.Document{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.exported = append(f.exported, docID)

	text, ok := f.docs[docID]
	if !ok {
		return meet.Document{}, meet.ErrNotFound
	}

	if len(text) > maxBytes {
		return meet.Document{Text: text[:maxBytes], Truncated: true}, nil
	}

	return meet.Document{Text: text}, nil
}
