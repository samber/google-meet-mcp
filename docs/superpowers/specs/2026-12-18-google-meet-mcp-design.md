# google-meet-mcp: Design

Date: 2026-12-18. Status: implemented (tools in the tools design).

Module: `github.com/samber/google-meet-mcp`. License: MIT. Code and docs in English.

## 1. Origin

The shared architecture of the MCP servers of this project: `internal/mcpauth` (identical to the other 4 MCP repos), config flags and env vars, metrics, `/health`, jobs, store, limits, shutdown, plugins and site layout.

## 2. What is Meet specific

- Upstream API: Google Meet REST API v2 (`meet.googleapis.com`), through `google.golang.org/api/meet/v2`.
- OAuth scope requested today: `meetings.space.readonly` (plus `openid`, `email`). `meetings.space.created` and `meetings.space.settings` are declared in `internal/google/upstream.go` constants but not requested.
- MCP auth scope string: `meet`. Callback path: `/oauth/google/callback`. Refresh tokens: 180 days.
- The skeleton shipped one reference tool; the 8 real tools replaced it (see the tools design).

## 3. Open decisions

- Tool set: spaces, conference records, participants, recordings, transcripts, smart notes; read only or read and write.
- Scope set, and Google verification plan (Meet scopes are sensitive or restricted).
- Final product name, domains, branding, legal pages.

## 4. History

Goals, auth flow, token storage, limits, shutdown and observability are described in `internal/mcpauth/README.md`, `docs/security.md` and `docs/self-hosting.md`.
