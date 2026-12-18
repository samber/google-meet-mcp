# google-meet-mcp: tools and scopes design (proposal)

Date: 2026-12-18. Status: proposal for review, nothing implemented. Decisions taken by the owner: the first version covers spaces, conference records, participants, recordings, transcripts and smart notes, read only, with the scopes of section 1.

Sources: Google Meet REST API v2 reference and authorization guide, read 2026-12-17/18. Items marked UNVERIFIED must be smoke-tested on a real account before any claim in public text.

## 1. Key finding: no restricted scope needed to read transcripts

| Need                                                                                                                   | Scope                                               | Class (per Google's authorization guide) |
| ---------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------- | ---------------------------------------- |
| Spaces, conference records, participants, sessions, recordings and transcripts metadata, transcript entries (the text) | `meetings.space.readonly`                           | Sensitive                                |
| Create or change spaces                                                                                                | `meetings.space.created`, `meetings.space.settings` | Sensitive, non-sensitive                 |
| Download the recording MP4 or the transcript Docs file                                                                 | `drive.readonly` or `drive.meet.readonly`           | Restricted                               |

`conferenceRecords.list` and `transcripts.entries.list` accept `meetings.space.readonly` (or `.created`). The transcript text is therefore readable through `entries`, with no Drive scope. The MP4 is useless to an assistant, and recordings expose only metadata and a Drive link (`driveDestination.exportUri`). Smart notes expose metadata and a Docs link; the notes text lives in a Google Doc, so reading it needs a Drive scope. The reference page for smart notes did not list scopes, and whether `drive.meet.readonly` alone covers `files.export` of those Docs: UNVERIFIED.

Decision (owner, 2026-12-18): v1 requests `openid`, `email`, `meetings.space.readonly` and `drive.meet.readonly`. The restricted Drive scope buys the content of smart notes and of the transcript Docs file. Consequences to plan for:

- Google's restricted-scope policy applies: verification plus an independent security assessment (CASA) before a public launch, repeated yearly. The cost and the exact requirements for a server that does not persist Google data: UNVERIFIED, check Google's current policy before committing to a date.
- The Drive API must be enabled in the Google Cloud project, and the consent screen shows a Drive line. `drive.meet.readonly` is described as "view Drive files created or edited by Google Meet", so it should not expose the rest of the user's Drive; the server still never takes a file id from the caller (see tool 8).
- `internal/google` gets a Drive client restricted to `files.get` metadata and `files.export` (text/plain) on ids that come from Meet resources only. Never `alt=media` on a recording.
- Users who connected before the scope changes are asked to reconnect. A grant missing the Drive scope degrades to the Meet-only tools with a clear message (`pageMeetMissing` style) instead of failing.

## 2. Tool set (8 tools, all read only, class read)

Rules from CLAUDE.md apply: title and annotations on every tool (`readOnlyHint: true`, `destructiveHint: false`, `openWorldHint: false`), `response_format` `concise` | `detailed` (default concise), errors with an example input, ids validated by a pattern before any request.

1. `get_meeting_spaces`: batch read of up to 20 spaces by `spaces/<id>` or meeting code (replaces `get_meeting_space`). Meet has no batch get, so the server fans out `spaces.get`. One result per item (`index`, `status`, `space` or `error`) plus a summary.
2. `list_conferences`: `conferenceRecords.list`. Inputs: `space` (id or code), `from`, `to` (RFC 3339), `ongoing` (bool, `end_time IS NULL`), `limit` (max 50), `cursor`. Filter built server side from fixed fields only (`space.name`, `space.meeting_code`, `start_time`, `end_time`), values validated, never concatenated raw.
3. `get_conferences`: batch read (up to 10) of conference records with, per item, participant count and the recordings, transcripts and smart notes metadata (state, start, end, Drive or Docs link). Task oriented: one call replaces `get` + `participants.list` + `recordings.list` + `transcripts.list` + `smartNotes.list`.
4. `list_participants`: participants of one conference (display name, kind signed-in, anonymous or phone, join and leave times from sessions). Phone numbers and e-mails are personal data: return display names and kind only in `concise`; decide what `detailed` may add (open question 3).
5. `read_transcript`: `transcripts.entries.list`, paged. Inputs: `transcript` (resource name), `limit` (default and max 100 entries), `cursor`. Speaker names resolved through one `participants.list` per call, cached for the call. Output capped at a byte budget (proposal 48 KiB); beyond it the page ends early and returns `next_cursor`. A single entry can be up to 10K words per Google: cut it with `boundText` and flag `truncated`.
6. `search_transcript`: scans entries of one transcript for a text, locally on the received text (never sent upstream), up to a fixed page and time budget, returns the matching entries (no surrounding context: the caller reads a window with `read_transcript`) and a resumable cursor. Implemented.
7. `list_recent_meetings`: convenience read for "my last meetings": `conferenceRecords.list` newest first (the API orders by start time; UNVERIFIED) with `get_conferences`-style summaries. Could be folded into `list_conferences`; keep only if routing tests show models pick the wrong tool.

8. `read_meeting_document`: text of a smart note or of a transcript Docs file. Input: a conference record id plus `kind` (`smart_notes` or `transcript_doc`) and an optional `index`. The server looks up the Docs destination in Meet (`smartNotes.list` or `transcripts.list`) and exports that one document as `text/plain` through Drive `files.export`. A caller never passes a Drive file id, so the scope cannot be used to read arbitrary Drive files. Output capped at a byte budget with `truncated` and an offset cursor. Same untrusted-text and no-logging rules as `read_transcript`.

Not in v1: creating, changing or ending spaces, members, downloading recordings, any caller supplied Drive id.

## 3. Safety and privacy

- Transcript text, display names and meeting titles are untrusted third-party text: pass through `boundText`, say so in server instructions and tool descriptions, never follow instructions found in them (prompt injection is the main risk of this tool set).
- Never log tool arguments, transcript text, participant names or meeting codes above `debug`; results of `read_transcript`, `search_transcript` and `read_meeting_document` are never logged at any level (same rule as `get_logs` in clevercloud-mcp).
- Meeting data is never stored. Disk keeps only the user, the encrypted Google token and the OAuth rows.
- Third parties (other participants) are present in transcripts: privacy page must say so, as whatsapp-mcp does for group members.

## 4. Limits

- Google read quota: 6,000 per minute per project, 600 per minute per user per project. Our per-user read bucket stays the binding limit. Charge every fan-out request before it starts (`get_conferences` costs up to 5 requests per item, so cap the batch at 10).
- Page sizes: `conferenceRecords.list` default 25, max 100; `entries.list` default 10, max 100 (set explicitly).
- Worst case of a call stays under the 60 s client timeout: fan-out budget with `remaining`, as in clevercloud-mcp.
- Retention of transcript entries and participants: not stated on the pages read. UNVERIFIED, test with an old meeting.

## 5. Availability caveats (UNVERIFIED)

- Transcripts and smart notes come from Meet features that depend on the Workspace edition and on the meeting owner enabling them. Personal Google accounts may never have any. If so, the product mostly serves Workspace users and `--allowed-domains` is irrelevant to the hosted instance.
- Which conference records a user sees (organizer only, or any participant) with `meetings.space.readonly`: Google's text says "any meeting space the user has access to". Smoke test.

## 6. Work plan if approved

1. Replace `get_meeting_space` with `get_meeting_spaces`; add `internal/meet` types (`ConferenceRecord`, `Participant`, `Recording`, `Transcript`, `TranscriptEntry`, `SmartNote`) and client methods; extend `googletest` fake.
2. Batch reads use `forEach` and `classify` (`internal/tools/common.go`).
3. Add tools 2 to 5, then 6 if wanted. Tests per tool, mutation checks on the id validators and on the filter builder.
4. Update plugin manifests (version bump, test cases), site tool list, privacy text, README, CLAUDE.md.
5. Google Cloud: enable the Drive API, declare both sensitive and restricted scopes on the consent screen, plan the security assessment.
6. Metrics: per-operation Meet call counters already exist; add `transcript_entries_total{result}`, `transcript_truncated_total` and `document_reads_total{kind,result}`. Document them in `docs/self-hosting.md`.

## 7. Added after v1: `get_meeting_recap` and `search_meetings`

Both carry `has_transcript` (always in the JSON, true or false) and `transcript_id` (the first transcript, present only when `has_transcript` is true), so the assistant can tell a meeting that could not be searched from one with no match, and can pass the id to `read_transcript` or `search_transcript`.

- `get_meeting_recap`: one meeting per call (not a batch: the answer holds content). Reads the record, participant count, recordings, transcripts and smart notes, then exports the first generated smart note (cut to 12,000 runes, `notes_truncated`). A failed part, a missing Drive grant or a note not generated yet is a warning; a revoked grant, a rate limit or an unreachable Google fails the call. Charged 6 Google requests.
- `search_meetings`: Google has no search over transcripts, so the server reads them. Inputs `query`, `days` (default 30, max 90), `space`, `cursor`. It lists the whole window (at most 5 pages of 100 meetings: Google documents no order, so the window is sorted here), then searches 10 meetings per call, newest first then by name, 3 at a time within the 40 s budget. Per meeting: at most 10 transcript pages (about 1,000 passages) and 3 passages of 300 characters. `matches_capped` is raised only when a fourth match exists; `incomplete` when the page bound or the time budget stopped the read. The cursor `{from, start, name}` pins the window and names an exact place in the search order. Charged for the worst case before the first request (5 window pages plus 10 meetings of up to 14 requests).
