/** Public origin of the website; canonical URLs and the sitemap derive from it. */
export const SITE_URL = "https://google-meet-mcp.samber.dev";

/** Product name, shown in titles, structured data and llms.txt. */
export const SITE_NAME = "Google Meet MCP";

/** One-sentence description of the service, reused by structured data and llms.txt. */
export const SITE_SUMMARY =
  "A remote MCP server that lets Claude and ChatGPT read your Google Meet meetings, transcripts and smart notes, with your consent.";

/** Connector URL users paste into Claude or ChatGPT: the MCP server's endpoint. */
export const MCP_URL = "https://mcp.google-meet-mcp.samber.dev/mcp";

/** Source repository of the open-source server. */
export const REPO_URL = "https://github.com/samber/google-meet-mcp";

/** Person who operates the hosted instance, named in the policy and the terms. */
export const OPERATOR_NAME = "Samuel Berthe";

/** The operator's LinkedIn profile, linked from the operator's name in the footer. */
export const OPERATOR_LINKEDIN = "https://www.linkedin.com/in/samuelberthe";

/** The operator's GitHub profile, the owner of the repository above. */
export const OPERATOR_GITHUB = "https://github.com/samber";

/** Ko-fi page where visitors can chip in for hosting costs; linked from the header and the footer. */
export const DONATE_URL = "https://ko-fi.com/samuelberthe";

/** Documentation in the repository, linked from llms.txt and structured data. */
export const SELF_HOSTING_URL = `${REPO_URL}/blob/main/docs/self-hosting.md`;
export const SECURITY_URL = `${REPO_URL}/blob/main/docs/security.md`;

/** Days of inactivity after which the server purges an account. Matches `inactivityWindow` in internal/jobs. */
export const INACTIVITY_DAYS = 180;

/** Public contact address for privacy and terms questions. */
export const OPERATOR_EMAIL = "hello@samuel-berthe.fr";

/** Branding rule: "Google" is used descriptively only. This sentence appears in the footer and on the privacy page. */
export const NOT_AFFILIATED =
  "Google Meet MCP is an independent open source project, not affiliated with or endorsed by Google.";

export type ToolGroup = "spaces" | "meetings" | "transcripts";

export type Tool = {
  /** MCP tool name, exactly as registered in internal/tools; scripts/check-dist.mjs compares them. */
  name: string;
  /** What it does, in the user's words. */
  summary: string;
  group: ToolGroup;
};

export const TOOLS: readonly Tool[] = [
  {
    name: "get_meeting_spaces",
    summary: "Read up to 20 Meet spaces by id or meeting code: link, access type and whether a conference is running.",
    group: "spaces",
  },
  {
    name: "list_conferences",
    summary: "List the meetings you can see, filtered by space, time window or ongoing.",
    group: "meetings",
  },
  {
    name: "get_conferences",
    summary: "Read up to 10 meetings at once: times, participants, recordings, transcripts and smart notes.",
    group: "meetings",
  },
  {
    name: "list_recent_meetings",
    summary: "Your latest meetings, newest first, with participant counts and what each produced.",
    group: "meetings",
  },
  {
    name: "list_participants",
    summary: "Who joined one meeting, by display name and kind, with join and leave times.",
    group: "meetings",
  },
  {
    name: "get_meeting_recap",
    summary: "Recap one meeting in a single call: who joined, whether it has a transcript, and the text of its smart notes.",
    group: "meetings",
  },
  {
    name: "read_transcript",
    summary: "Read what was said in a meeting, in order, with the speaker of each passage.",
    group: "transcripts",
  },
  {
    name: "search_transcript",
    summary: "Find the passages of one transcript that mention a name, a decision or a keyword.",
    group: "transcripts",
  },
  {
    name: "search_meetings",
    summary: "Find which of your recent meetings discussed a name, a decision or a number, without opening each transcript.",
    group: "transcripts",
  },
  {
    name: "read_meeting_document",
    summary: "Read the smart notes of a meeting, or its transcript as a Google Doc, as plain text.",
    group: "transcripts",
  },
];

export const TOOL_GROUPS: readonly { group: ToolGroup; title: string }[] = [
  { group: "spaces", title: "Look up your meeting spaces" },
  { group: "meetings", title: "Find and understand your meetings" },
  { group: "transcripts", title: "Read what was said" },
];

/**
 * What the server keeps, in plain words for non-technical visitors. Same facts as README
 * "What is stored" and the privacy policy, which give the technical detail.
 */
export const STORED: readonly string[] = [
  "Your Google account id and e-mail address",
  "A fingerprint of the pass your assistant uses, never the pass itself",
  "Which assistant apps connected, such as Claude or ChatGPT",
];

/** What the server never keeps. Mirrors README "What is stored" and the privacy policy. */
export const NEVER_STORED: readonly string[] = [
  "Your meetings: spaces, participants, transcripts, smart notes or any other field Google returns",
  "Tool inputs and outputs exchanged with your assistant",
  "Any token in clear",
  "Meeting data, tool arguments or results in logs at the default log level",
];

export type FaqEntry = {
  question: string;
  /** Plain text: the same string feeds the page, the FAQPage structured data and llms.txt. */
  answer: string;
};

/** Questions people ask before connecting. Every answer restates a fact from the README, the privacy policy or the code. */
export const FAQ: readonly FaqEntry[] = [
  {
    question: "Can Claude access my Google Meet spaces?",
    answer:
      "Yes. Add the connector URL to Claude as a custom connector, sign in with Google and approve access. Claude can then read your meetings, their transcripts and their smart notes. You can revoke access at any time from your Google account.",
  },
  {
    question: "Does it work with ChatGPT?",
    answer:
      "Yes. Turn on developer mode in ChatGPT, create an app with the same connector URL and sign in with Google. It works the same way as in Claude.",
  },
  {
    question: "Is it free?",
    answer:
      "Yes. The hosted service is free, with no promise of availability, and the server is open source under the MIT license. You can also run your own copy.",
  },
  {
    question: "Does it store my meetings?",
    answer:
      "No. Every tool call reads Google directly. The server keeps only what it needs to keep you signed in: your Google account id and e-mail address, your Google tokens (encrypted), and a fingerprint of the pass your assistant uses. Meeting data is never stored, and tool arguments or results are not logged at the default log level.",
  },
  {
    question: "Why does a meeting have no transcript or notes?",
    answer:
      "Recordings, transcripts and smart notes depend on the Google Workspace plan of the meeting owner and on whether they turned the feature on. A meeting without them shows an empty list, and a personal Google account may have none. The server only reads what Google saved: it cannot turn these features on.",
  },
  {
    question: "Can it change or delete my meetings?",
    answer:
      "No. The server only reads. It asks Google for read access to your meetings and to the Drive files Meet generates, and has no tool that creates, changes, records or ends a meeting. Recordings are returned as links only: the video is never downloaded.",
  },
  {
    question: "How do I disconnect and erase my data?",
    answer: `Revoke access at myaccount.google.com/permissions: the server deletes your data the next time your assistant uses the connector. You can also e-mail the operator at ${OPERATOR_EMAIL} to be disconnected. An account unused for ${INACTIVITY_DAYS} days is purged automatically.`,
  },
];

/** Date (YYYY-MM-DD) of the last change to the privacy policy or the terms. Update it with every edit of either page. */
export const LEGAL_UPDATED = "2026-12-18";
