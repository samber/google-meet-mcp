package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/samber/google-meet-mcp/internal/mcpauth"
	"github.com/samber/google-meet-mcp/internal/meet"
)

// Response formats of the read tools that accept response_format.
const (
	formatConcise  = "concise"
	formatDetailed = "detailed"
)

// Per-item statuses of the batch tools.
const (
	itemOK         = "ok"
	itemError      = "error"
	itemNotStarted = "not_started"
)

// Resource name examples shown in errors, so a model can correct itself.
const (
	conferenceExample = "conferenceRecords/abc123"
	transcriptExample = "conferenceRecords/abc123/transcripts/def456"
)

// Limits shared by the tools. Each is sized from Google's read quota (600 per
// minute per user) or from what fits a client's 60 s request timeout.
const (
	// fanOutConcurrency is how many items of a batch run at once: enough to
	// finish a batch in time, few enough to stay far under Google's quota.
	fanOutConcurrency = 3
	// fanOutBudget stops a batch from starting new items, so the call ends
	// under a 60 s client timeout. Items not started are reported.
	fanOutBudget = 40 * time.Second
	// requestsPerToken is how many upstream requests one rate-limit token of
	// the user's read bucket pays for. The call's own first token is paid by
	// the middleware.
	requestsPerToken = 10
	// maxCursorLen bounds a cursor before it is decoded.
	maxCursorLen = 1500
	// maxTokenLen bounds the Google page token inside a cursor.
	maxTokenLen = 900
	// maxSkip bounds the entries skipped in a page of a cursor: a transcript
	// page holds at most transcriptPageSize entries.
	maxSkip = 100
	// nameRunes bounds a display name or a title shown to the assistant.
	nameRunes = 100
)

// Resource name shapes passed to Google. Anything else (query strings, dot
// segments, other collections) could address another resource.
var (
	conferenceRe = regexp.MustCompile(`^conferenceRecords/[A-Za-z0-9_-]+$`)
	transcriptRe = regexp.MustCompile(`^(conferenceRecords/[A-Za-z0-9_-]+)/transcripts/[A-Za-z0-9_-]+$`)
	tokenRe      = regexp.MustCompile(`^[A-Za-z0-9_=+/.-]*$`)
)

// detailedFormat validates response_format: concise (default) or detailed.
func detailedFormat(format string) (bool, error) {
	switch format {
	case "", formatConcise:
		return false, nil
	case formatDetailed:
		return true, nil
	}

	return false, newToolError(`response_format must be "concise" or "detailed"`)
}

// conferenceName validates a conference record resource name.
func conferenceName(ref string) (string, error) {
	if !conferenceRe.MatchString(ref) {
		return "", newToolError(fmt.Sprintf("conference must look like %q", conferenceExample))
	}

	return ref, nil
}

// clean drops control characters (newline and tab kept) and invalid UTF-8:
// text from Meet is third-party data and must not carry terminal or
// formatting tricks.
func clean(s string) string {
	s = strings.ToValidUTF8(s, "")

	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || !unicode.IsControl(r) {
			return r
		}

		return -1
	}, s)
}

// boundText cleans s and cuts it to at most limit runes; cut reports a cut.
func boundText(s string, limit int) (out string, cut bool) {
	s = clean(s)
	if utf8.RuneCountInString(s) <= limit {
		return s, false
	}

	return string([]rune(s)[:limit]), true
}

// oneLine is a display name: bounded, on one line.
func oneLine(s string) string {
	s, _ = boundText(s, nameRunes)

	return strings.Join(strings.Fields(s), " ")
}

// pageCursor is the opaque cursor of the paged tools: Google's page token,
// plus the entries of that page already returned. The skip lets a call stop
// inside a page (byte budget, match limit) and resume exactly after it.
type pageCursor struct {
	Token string `json:"t,omitempty"`
	Skip  int    `json:"s,omitempty"`
}

// encodeCursor returns the cursor handed to the assistant, "" for the start.
func encodeCursor(c pageCursor) string {
	if c == (pageCursor{}) {
		return ""
	}

	b, err := json.Marshal(c)
	if err != nil {
		// A struct of a string and an int cannot fail to marshal.
		panic(fmt.Sprintf("tools: encode cursor: %v", err))
	}

	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeCursor parses a cursor the assistant sent back. Every field is
// checked: the token goes to Google as a query value.
func decodeCursor(s string) (pageCursor, error) {
	if s == "" {
		return pageCursor{}, nil
	}

	bad := newToolError("cursor is not valid: pass next_cursor from the previous answer unchanged")
	if len(s) > maxCursorLen {
		return pageCursor{}, bad
	}

	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return pageCursor{}, bad
	}

	var c pageCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return pageCursor{}, bad
	}

	if len(c.Token) > maxTokenLen || !tokenRe.MatchString(c.Token) || c.Skip < 0 || c.Skip > maxSkip {
		return pageCursor{}, bad
	}

	return c, nil
}

// clampLimit applies a default to an unset limit and checks the bounds.
func clampLimit(limit, def, upper int) (int, error) {
	switch {
	case limit == 0:
		return def, nil
	case limit < 1 || limit > upper:
		return 0, newToolError(fmt.Sprintf("limit must be between 1 and %d", upper))
	}

	return limit, nil
}

// toolset carries the dependencies the tool bodies need beyond the Meet
// client the middleware hands them.
type toolset struct{ deps Deps }

// Names of the tools that report failed items in the logs.
const (
	toolGetMeetingSpaces   = "get_meeting_spaces"
	toolGetConferences     = "get_conferences"
	toolListRecentMeetings = "list_recent_meetings"
	toolGetMeetingRecap    = "get_meeting_recap"
	toolSearchMeetings     = "search_meetings"
)

// itemLog is the logger of tool's failed items.
func (t toolset) itemLog(tool string) itemLog { return itemLog{log: t.deps.logger(), tool: tool} }

// charge pays the read-bucket tokens of a call that fans out to upstream
// requests: one token per requestsPerToken requests, the first token being
// the middleware's. The bucket caps the charge at its burst, so a call never
// becomes impossible; it refuses the call when the user has no tokens left.
func (t toolset) charge(ctx context.Context, upstream int) error {
	extra := upstream / requestsPerToken
	if extra == 0 {
		return nil
	}

	userID, _ := mcpauth.UserID(ctx)
	if ok, retry := t.deps.Limiter.AllowN(userID, false, extra); !ok {
		return &toolError{msg: meet.RateLimitedError{RetryAfter: retry}.Error(), rateKind: rateKindRead}
	}

	return nil
}

// itemPanic carries a panic of a batch item to the caller's goroutine with
// the stack of the item, where the panic happened.
type itemPanic struct {
	value any
	stack []byte
}

// forEach runs fn for each index in [0, n), at most fanOutConcurrency at once,
// and stops starting items once fanOutBudget has passed or ctx ends. It
// returns the indexes it did not start, and waits for the running items. A
// panic in an item is raised again once all items are done.
func forEach(ctx context.Context, n int, fn func(ctx context.Context, i int)) (notStarted []int) {
	ctx, cancel := context.WithTimeout(ctx, fanOutBudget)
	defer cancel()

	var (
		wg        sync.WaitGroup
		sem       = make(chan struct{}, fanOutConcurrency)
		panicOnce sync.Once
		panicked  *itemPanic
	)

	for i := range n {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			notStarted = append(notStarted, i)

			continue
		}

		wg.Go(func() {
			defer func() { <-sem }()
			// A panic in an item must not crash the server from this goroutine:
			// it is caught here and raised again in the caller's goroutine,
			// where runTool recovers it like any other tool panic.
			defer func() {
				if r := recover(); r != nil {
					panicOnce.Do(func() { panicked = &itemPanic{value: r, stack: debug.Stack()} })
				}
			}()

			fn(ctx, i)
		})
	}

	wg.Wait()

	if panicked != nil {
		panic(*panicked)
	}

	return notStarted
}

// classify splits a failed upstream call into what belongs to one item and
// what ends the whole call. A missing resource, a malformed request and an
// upstream status are the item's own: text is returned. A revoked grant, a
// rate limit, an unreachable Google, a cancellation or an unexpected error
// concern every item and the operator: fatal is returned, to fail the call
// like a single-item tool would.
func classify(err error, notFound string) (text string, fatal error) {
	mapped := mapError(err, notFound)

	te, ok := errors.AsType[*toolError](mapped)
	if !ok {
		return "", mapped
	}

	if te.cause != nil || te.rateKind != "" || te.canceled || te.unreachable || te.msg == msgUpstreamAuth {
		return "", te
	}

	return te.msg, nil
}

// itemLog logs the failures of a batch tool that the call survives: a failed
// item or a failed part of an answer. Such a failure never reaches the call
// line, which only sees the call's own error. Fixed labels only, never text.
type itemLog struct {
	log  *slog.Logger
	tool string
}

// failed logs one failure of item index. A missing resource only counts in the
// answer, so it is not logged.
func (l itemLog) failed(ctx context.Context, index int, err error) {
	te, ok := errors.AsType[*toolError](err)
	if !ok || te.logClass() == errorClassNotFound {
		return
	}

	attrs := []slog.Attr{
		slog.String("tool", l.tool),
		slog.Int("item", index),
		slog.String(keyErrorClass, te.logClass()),
	}

	if te.cause != nil {
		attrs = append(attrs, slog.Any("error", te.cause))
	}

	l.log.LogAttrs(ctx, te.level(), msgItemFailureLog, attrs...)
}

// invalid logs the refusal of one item's input and returns the text the
// assistant sees.
func (l itemLog) invalid(ctx context.Context, index int, err error) string {
	l.failed(ctx, index, err)

	return err.Error()
}

// classify is the package function of that name, logging the failure of an
// item the call survives.
func (l itemLog) classify(ctx context.Context, index int, err error, notFound string) (text string, fatal error) {
	text, fatal = classify(err, notFound)
	if fatal == nil {
		l.failed(ctx, index, mapError(err, notFound))
	}

	return text, fatal
}

// firstErr keeps the first fatal error of the items of a batch.
type firstErr struct {
	mu  sync.Mutex
	err error
}

func (f *firstErr) set(err error) {
	if err == nil {
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.err == nil {
		f.err = err
	}
}

func (f *firstErr) get() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.err
}

// arraySchema infers the input schema of In and bounds the array property
// field to [1, upper] items.
func arraySchema[In any](field string, upper int) *jsonschema.Schema {
	var zero In

	s, err := jsonschema.For[In](nil)
	if err != nil {
		// Same outcome as mcp.AddTool on a bad schema: a registration bug.
		panic(fmt.Sprintf("tools: input schema of %T: %v", zero, err))
	}

	prop, ok := s.Properties[field]
	if !ok {
		panic(fmt.Sprintf("tools: input schema of %T has no property %q", zero, field))
	}

	minItems := 1
	prop.MinItems, prop.MaxItems = &minItems, &upper

	return s
}

// sensitiveOutput marks the outputs holding meeting content (transcript text,
// document text): the call log never records them, even at debug.
type sensitiveOutput interface{ sensitiveOutput() }
