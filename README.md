# Google Meet MCP

> Ask Claude or ChatGPT about your Google Meet meetings: transcript summaries, decisions, next steps.

[![tag](https://img.shields.io/github/tag/samber/google-meet-mcp.svg)](https://github.com/samber/google-meet-mcp/releases)
![Go Version](https://img.shields.io/badge/Go-%3E%3D%201.26-%23007d9c)
[![GoDoc](https://godoc.org/github.com/samber/google-meet-mcp?status.svg)](https://pkg.go.dev/github.com/samber/google-meet-mcp)
![Build Status](https://github.com/samber/google-meet-mcp/actions/workflows/test.yml/badge.svg)
[![Go report](https://goreportcard.com/badge/github.com/samber/google-meet-mcp)](https://goreportcard.com/report/github.com/samber/google-meet-mcp)
[![Coverage](https://img.shields.io/codecov/c/github/samber/google-meet-mcp)](https://codecov.io/gh/samber/google-meet-mcp)
[![Contributors](https://img.shields.io/github/contributors/samber/google-meet-mcp)](https://github.com/samber/google-meet-mcp/graphs/contributors)
[![License](https://img.shields.io/github/license/samber/google-meet-mcp)](./LICENSE)

<img width="1904" height="640" alt="image" src="https://github.com/user-attachments/assets/ed5510f7-eefd-46c0-957b-03dab43e87d9" />

`google-meet-mcp` is a **remote** [MCP](https://modelcontextprotocol.io) server. One instance serves many Google accounts, each isolated from the others. See the [landing page](https://google-meet-mcp.samber.dev) to join.

**See also:**

- [Clever Cloud MCP](https://clevercloud-mcp.samber.dev): Manage your Clever Cloud applications, add-ons, deployments, logs and metrics from your assistant
- [Google Contacts MCP](https://google-contacts-mcp.samber.dev): Search, create, enrich and label your Google Contacts
- [Google Search Console MCP](https://google-search-console-mcp.samber.dev): Ask why your Google traffic moved, check indexing, manage sitemaps
- [Tesla Companion MCP](https://tesla-mcp.samber.dev): Read your Tesla battery, charging, location and Powerwall data, read-only
- [Trakt MCP](https://trakt-mcp.samber.dev): Browse Trakt's catalog and manage your watchlist, history, ratings and lists
- [WhatsApp MCP](https://whatsapp-mcp.samber.dev): Read your WhatsApp chats and, when enabled, send messages through a linked device

## 🛠️ Tools

| Tool                    | What it does                                                                                                                                                                                                  |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `get_meeting_spaces`    | Reads up to 20 meeting spaces by id (`spaces/abc123`) or meeting code (`abc-mnop-xyz`): link, access type and the running meeting, if any. One result per item.                                               |
| `list_conferences`      | Lists the meetings the user can see, with filters (space, time window, ongoing) and a cursor.                                                                                                                 |
| `get_conferences`       | Reads up to 10 meetings at once: times, participants, recordings, transcripts and smart notes.                                                                                                                |
| `list_recent_meetings`  | The latest meetings, newest first, with participant counts and what each produced.                                                                                                                            |
| `list_participants`     | Who joined one meeting: display name, kind and times. No phone numbers or e-mail addresses.                                                                                                                   |
| `get_meeting_recap`     | Recaps one meeting in a call: times, participants, recordings, the `has_transcript` flag with the `transcript_id`, and the text of the smart notes.                                                           |
| `read_transcript`       | Reads a transcript in order, with the speaker of each passage, in pages with a cursor.                                                                                                                        |
| `search_transcript`     | Finds the passages of one transcript that contain a text, with a resumable cursor.                                                                                                                            |
| `search_meetings`       | Finds which recent meetings discussed a text: reads up to 10 transcripts per call, newest first, and returns the first matching passages of each with `has_transcript` and `transcript_id`. Resumable cursor. |
| `read_meeting_document` | Reads the smart notes of a meeting, or its transcript as a Google Doc, as plain text in pages. The caller never passes a Drive id.                                                                            |

Every tool is read only. Recordings are returned as links only: the video is never downloaded. Transcript text, names and titles are third party text: the tool descriptions tell the model never to follow instructions found in them. Add a tool in `internal/tools`, its Meet call in `internal/meet` and `internal/google/meet.go`, then list it here, in the plugin manifests and on the site.

## 🚀 Getting started

### Create the Google OAuth app

Self-hosting needs your own Google OAuth client. [Create the Google OAuth app](docs/google-oauth-setup.md) walks through the Google Cloud project, the Meet and Drive APIs, the consent screen, the four scopes, the redirect URI, publishing and verification.

### Connect Claude and ChatGPT

The connector URL is `https://mcp.google-meet-mcp.samber.dev/mcp` (or your own base URL followed by `/mcp`).

**Claude** (claude.ai, Desktop, mobile):

1. Open **Settings > Connectors**, choose **Add custom connector**, paste the URL. Leave the OAuth client id and secret empty.
2. Click **Connect**, then approve on the consent page and allow access to your Google Meet meetings. Keep the Meet box ticked: the server refuses the connection without it, and tick the Drive box too to read smart notes, and its refusal page offers a button to authorize again.
3. Enable the connector in a conversation: "What were my last 3 Google Meet meetings?".

On Team and Enterprise plans, an owner may have to add the connector first.

**ChatGPT:**

1. Turn on developer mode in **Settings** (under **Apps & Connectors > Advanced settings** or **Plugins**, depending on your version).
2. Choose **Create app**, paste the URL, select OAuth, save, then sign in as above.

Available plans change often: check OpenAI's documentation before you start.

## 😰 Known limits

- **Your Google Workspace plan decides what exists.** Recordings, transcripts and smart notes depend on the meeting owner's Workspace plan and on whether they turned the feature on. A meeting without them returns an empty list, and a personal Google account may have none. The server cannot enable them.

## 👮 Security

Design and protections (OAuth 2.1, token handling, encryption, SSRF guards) are described in [Security notes](docs/security.md).

## 🏃 Self-hosting

A hosted instance is available at `https://mcp.google-meet-mcp.samber.dev/mcp`.

You can also run your own: it is a single Go binary with one SQLite file, see [Self-hosting](docs/self-hosting.md).

## 🤝 Contributing

- Ping me on Twitter [@samuelberthe](https://twitter.com/samuelberthe) (DMs, mentions, whatever :))
- Fork the [project](https://github.com/samber/google-meet-mcp)
- Fix [open issues](https://github.com/samber/google-meet-mcp/issues) or request new features

Don't hesitate ;)

```bash
# Install some dev dependencies
make tools

# Run tests
make test
# or
make watch-test
```

## 👤 Contributors

![Contributors](https://contrib.rocks/image?repo=samber/google-meet-mcp)

## 💫 Show your support

Give a ⭐️ if this project helped you!

[![GitHub Sponsors](https://img.shields.io/github/sponsors/samber?style=for-the-badge)](https://github.com/sponsors/samber)

## 📝 License

Copyright © 2026 [Samuel Berthe](https://github.com/samber).

This project is [MIT](./LICENSE) licensed.
