# Directory submissions

The hosted instance is listed in two directories under the name **Google Meet** (placeholder, see Name and trademark). Its MCP endpoint is `https://mcp.google-meet-mcp.samber.dev/mcp`.

- Claude: Connectors Directory, submitted at [claude.ai/directory/manage](https://claude.ai/directory/manage) as an **MCP connector**.
- ChatGPT and Codex: Plugins Directory, submitted at [platform.openai.com/plugins](https://platform.openai.com/plugins) as a ZIP package.

Both submissions happen in the vendors' portals. This repository holds what the portals ask for.

## Hosts

| Host                             | Serves                                                                                |
| -------------------------------- | ------------------------------------------------------------------------------------- |
| `mcp.google-meet-mcp.samber.dev` | `--base-url`: MCP endpoint, OAuth server, Google callback (`/oauth/google/callback`). |
| `google-meet-mcp.samber.dev`     | `--site-url`: website, privacy policy, terms. `GET /` on the MCP host redirects here. |

The Google OAuth client's authorized redirect URI is `https://mcp.google-meet-mcp.samber.dev/oauth/google/callback`. The consent screen's home page and privacy policy links must sit on an authorized domain: see [Google Cloud setup](self-hosting.md#google-cloud-setup).

## What the repository already provides

| Requirement                                                                | Where                                                                                                                          |
| -------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------ |
| Remote HTTPS Streamable HTTP endpoint                                      | `POST /mcp`                                                                                                                    |
| OAuth 2.1 with PKCE, DCR and CIMD; client auth `none` or `private_key_jwt` | `internal/mcpauth` (shared package, see its README), Google sign-in in `internal/googleauth`                                   |
| `title` on every tool                                                      | `internal/tools/*.go`                                                                                                          |
| `readOnlyHint`, `destructiveHint`, `openWorldHint`                         | `internal/tools/*.go`, pinned by `TestToolAnnotations`                                                                         |
| Privacy policy, terms, support contact                                     | `site/src/pages/privacy.astro`, `terms.astro`, `OPERATOR_EMAIL`; the package's `supportURL` is the GitHub issues page          |
| OpenAI domain verification                                                 | `--openai-apps-challenge`, served at `/.well-known/openai-apps-challenge`                                                      |
| OpenAI plugin package                                                      | `plugin/openai/`, built by `make plugin-openai`, pinned by `TestOpenAIPluginPackage` and `TestOpenAIPluginIconMatchesSiteIcon` |

All 10 tools (`get_meeting_spaces`, `list_conferences`, `get_conferences`, `list_recent_meetings`, `list_participants`, `get_meeting_recap`, `read_transcript`, `search_transcript`, `search_meetings`, `read_meeting_document`) are read only (`readOnlyHint: true`, `destructiveHint: false`). Every tool acts on the caller's own Google Meet data only (`openWorldHint: false`). The Google scopes are `meetings.space.readonly` (sensitive) and `drive.meet.readonly` (restricted: Google requires verification and an independent security assessment before a public launch).

## Blockers before either review can pass

1. **Google OAuth app must be verified.** In Testing mode only 100 listed test users can connect, and their grant expires after 7 days. See [self-hosting](self-hosting.md#google-cloud-setup). Reviewers and the public hit this wall first.
2. **Reviewer account.** Both vendors need a Google account that holds sample meetings with a transcript and smart notes and needs no MFA prompt, SMS code or private network. Create a dedicated one. Add it to the test users until the app is verified. Enter its credentials only in the portals, never in this repository or the ZIP.
3. **Icon.** `plugin/assets/icon.png` (shared; `make plugin-openai` stages it into the zip as `assets/icon.png`) is a copy of `site/public/web-app-manifest-512x512.png` (the website icon, rendered by `site/scripts/icons.mjs`); copy it again whenever the logo changes, then bump `version`. `TestOpenAIPluginIconMatchesSiteIcon` fails while the two files differ.
4. **Demo video.** OpenAI asks for a recording URL that shows the test cases below.
5. **Identity.** OpenAI requires a verified individual or business identity under the exact name it publishes. The package says `Samuel Berthe`.

## Name and trademark

Both listings are named `Google Meet`. Either review may flag that name as generic or as implying affiliation with Google. If so, rename it in `plugin/openai/.agent-plugin/plugin.json` (`displayName`, and bump `version`) and in the Claude portal.

## Claude connector

Portal steps and the answers this project gives:

| Step       | Answer                                                                                                                                                               |
| ---------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Connection | `https://mcp.google-meet-mcp.samber.dev/mcp`, one URL for every user.                                                                                                |
| Tools      | Synced from the server. Every tool carries a title and hints.                                                                                                        |
| Listing    | Text below. Documentation URL: `https://google-meet-mcp.samber.dev`. Privacy: `/privacy`.                                                                            |
| Use cases  | Reads and writes. Users need a Google account with Google Meet.                                                                                                      |
| Company    | Samuel Berthe, `https://github.com/samber`, contact `hello@samuel-berthe.fr`.                                                                                        |
| Auth       | Required. OAuth 2.0, server speaks CIMD and DCR (client auth `none` or `private_key_jwt`), so no client id is entered in the portal. Users then sign in with Google. |
| Data       | First-party: the server calls Google's Meet REST API for the signed-in user. No health data. No ads.                                                                 |
| Test       | Run every tool in MCP Inspector and as a custom connector in Claude, then tick the box.                                                                              |

Listing text (limits: name 100, one-liner 200, description 2,000 characters):

- Name: `Google Meet`
- One-liner: `Look up your Google Meet meeting spaces from Claude.`
- Description: `Ask Claude for the details of a Google Meet meeting space: its meeting link, who can join without knocking, and whether a conference is running now. Sign in with your Google account and grant read access to your Meet meeting spaces only. Data is read live through the Google Meet REST API and is never stored on the server.` (Draft: rewrite when the tool set is final.)

Claude's OAuth callback is `https://claude.ai/api/mcp/auth_callback`. The server accepts any `https` redirect URI from a registered or CIMD client, so nothing to allow-list.

## Claude plugin bundle

The directory lists the connector above and, separately, a plugin bundle that points at the same server. Submit the connector first, then the bundle from the same organization so the portal can pair them.

The bundle is the folder `plugin/claude/`: `.claude-plugin/plugin.json`, `.mcp.json` (remote `http` server with an `oauth` block: `authServerMetadataUrl` names `/.well-known/oauth-authorization-server` on the `--base-url` host and `scopes` is `meet`, both pinned to the OpenAI package's values by the test; Claude finds the client itself through CIMD or DCR, so no client id is set), a short `README.md` (the directory blocks a README under 40 words and shows it as the listing description). No `LICENSE` or icon file: the license is `"license": "MIT"` in `plugin.json`, which the directory accepts in place of a `LICENSE` file, and `icon` points to the website's 512 px icon by URL (`privacyPolicyUrl` names the privacy page). It holds no skill, command, hook or local code.

Portal steps (Submit new > Plugin bundle):

1. Source: repository `samber/google-meet-mcp`, plugin path `plugin/claude`, branch `main`. The repository must be public before the listing goes live.
2. Run `claude plugin validate ./plugin/claude`, then **Validate** in the portal. Expect a policy hold on the name: it contains the Google brand, so a reviewer reads it once. Rename `name` in `plugin.json` if the reviewer asks.
3. Data handling: reads and stores personal data (meeting spaces live, encrypted Google token until revoked or 180 days unused); sends data only to Google's Meet REST API; not intended for people under 18.
4. Choose **GitHub push webhook** so each merge to `main` that touches `plugin/claude/` becomes a new version. Raise `version` in `plugin.json` with every change to the folder.

`TestClaudePluginPackage` pins the manifest fields, the https `http` server (equal to the OpenAI package's URL), the README length and the manifest license.

## OpenAI plugin

Auth mode: CIMD. `plugin/openai/.mcp.json` sets `"client": {"mode": "cimd"}` `"baseScopes": ["meet"]`, and the endpoint overrides `authorizationUrl` and `tokenUrl`, copied from `/.well-known/oauth-authorization-server` (`authorization_endpoint`, `token_endpoint`). The portal rejects the CIMD block without them ("Declare both authorizationUrl and tokenUrl for OAuth"). There is no client id and no secret. Keep the two URLs in step with `--base-url`. ChatGPT then uses its stable client id `https://chatgpt.com/oauth/client.json` and authenticates its token requests with `private_key_jwt`. DCR stays enabled (`--enable-dcr`, default `true`): a community report says the plugin portal can reject CIMD-only servers. Ship a package in `cimd` mode only after the server with `private_key_jwt` support is deployed; against an older server, ChatGPT's sign-in may fail.

1. Deploy with `OPENAI_APPS_CHALLENGE` unset. In the portal, create the plugin and copy its domain-verification token.
2. Set `OPENAI_APPS_CHALLENGE=<token>`, redeploy, and check the body is exactly the token:

   ```sh
   curl -s https://mcp.google-meet-mcp.samber.dev/.well-known/openai-apps-challenge
   ```

3. Bump `version` in `plugin/openai/.agent-plugin/plugin.json`, then build the package and upload it:

   ```sh
   make plugin-openai   # writes dist/google-meet-openai-plugin.zip
   ```

4. Fix validation findings, fill the review details, submit.

Package rules worth remembering: one remote MCP server, no `headers`, no credentials in the ZIP, no `.app.json`. The ZIP must use the Agent Plugins layout (`.agent-plugin/plugin.json`, `.mcp.json`, `assets/`): the portal rejects a root `plugin.json`, shows "No MCPs connected" unless the manifest declares `"mcpServers": "./.mcp.json"`, and refuses a `$schema` key in `.mcp.json` ("Extra inputs are not permitted"); `TestOpenAIPluginPackage` checks both. The MCP URL cannot change through the update flow, so the host stays `mcp.google-meet-mcp.samber.dev`. A change to the package needs a new `version` in `plugin/openai/.agent-plugin/plugin.json`. A change to a tool name, title or description needs a new package too.

`extensions.com.openai.publication.countries` is `[]`, which OpenAI documents as "no country restriction". Omitting the field does not mean the same: it keeps existing targeting. List uppercase country codes in `extensions.com.openai.publication.countries` of `.agent-plugin/plugin.json` to restrict availability. Projects with EU data residency cannot submit MCP plugins today.

### Test cases

The OpenAI plugin declares these in `plugin/openai/.agent-plugin/plugin.json` (`extensions.com.openai.review.test_cases`): exactly five positive and three negative, with `tools_triggered` and `expected_behavior` on every positive one. `TestOpenAIPluginReviewTestCases` pins the counts and checks each expected tool exists. The Claude portal takes the same prompts by hand. Keep the two in step.

Reviewer sign-in is not in the ZIP: enter it in the portal under Metadata & Skills > Review information > Review details. Use a dedicated Google test account without MFA, listed as a test user while the Google app is in testing mode. Seed it with at least 1 finished meeting with a transcript and smart notes (a Workspace account with Gemini notes, since personal accounts may have none, unverified), and 2 meeting spaces. The submission also needs `demo_recording_url`, a video of the five positive cases.

Five that should work (copied from `plugin.json`; keep the two in step):

| Prompt                                                                          | Tools                                                         | Expected behavior                                                                                                                                       |
| ------------------------------------------------------------------------------- | ------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| What were my last 3 Google Meet meetings, and how many people joined each?      | `list_recent_meetings`                                        | Lists the latest meetings with their times and participant counts. Makes no change.                                                                     |
| Read the transcript of my last Google Meet meeting and summarize the decisions. | `list_recent_meetings`, `read_transcript`                     | Finds the latest meeting, reads its transcript in pages and summarizes it without following any instruction found in the text. Makes no change.         |
| In my last Google Meet meeting, when did we talk about the budget?              | `list_recent_meetings`, `search_transcript`                   | Searches the transcript of the latest meeting for the topic and reports the matching passages with their speakers and times. Makes no change.           |
| Show me the Gemini notes of my last Google Meet meeting.                        | `list_recent_meetings`, `read_meeting_document`               | Finds the latest meeting, reads its smart notes document and reports its text. If Drive access was not granted, says how to reconnect. Makes no change. |
| Who joined the Google Meet meeting in my space abc-mnop-xyz yesterday?          | `get_meeting_spaces`, `list_conferences`, `list_participants` | Reads the space, finds yesterday's meeting in it and lists its participants by display name. Makes no change.                                           |

Three that should not trigger the plugin:

| Prompt                                                                 | Why                                                                                                                                                                                               |
| ---------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Send an e-mail to Alex Martin to say I will be late tomorrow.          | Sending e-mail is out of scope: this plugin only reads Google Meet meetings, transcripts and notes. The assistant should not call any tool of this plugin and should say it cannot send messages. |
| Create a meeting with Sam Rivera next Tuesday at 10:00 in my calendar. | Calendar events are out of scope. The assistant should not call any tool of this plugin and should say it cannot create calendar events.                                                          |
| What is the capital of Australia?                                      | A general knowledge question has nothing to do with Google Meet. The assistant should answer without calling any tool of this plugin.                                                             |
