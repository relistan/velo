// Temporary screenshot harness (copied into web/ by .meadow/shots.sh and
// removed afterwards; never committed). It mounts the real <App> on the test
// fakes with deterministic data, and uses the real viewport and theme seams so
// the browser's width and colour-scheme emulation drive the layout.
import { render } from "preact";
import { App } from "./app/App";
import { realClock } from "./app/clock";
import { browserRandom } from "./app/random";
import { browserViewport } from "./app/viewport";
import { browserSystemTheme } from "./app/systemTheme";
import { FakeApi } from "./testing/FakeApi";
import { FakeConfirm } from "./testing/FakeConfirm";
import { FakeEventSourceFactory } from "./testing/FakeEventSource";
import { FakeNavigation } from "./testing/FakeNavigation";
import "./design/base.css";

const people = [
  ["Ann Lee", "ann@example.com"],
  ["Priya Shah", "priya@example.com"],
  ["GitHub", "notifications@github.com"],
  ["Marcus Webb", "marcus@example.com"],
  ["Stripe", "receipts@stripe.com"],
  ["Dana Ortiz", "dana@example.com"],
  ["Linear", "team@linear.app"],
  ["Sam Okafor", "sam@example.com"],
  ["Figma", "hello@figma.com"],
  ["Rosa Kim", "rosa@example.com"],
] as const;
const subjects = [
  "Quarterly planning notes",
  "Your invoice is ready",
  "[velo] PR #214 merged",
  "Lunch on Thursday?",
  "Security alert for your account",
  "Re: Design review follow-ups",
  "Weekly digest",
  "Flight confirmation: SFO to DUB",
  "Welcome aboard",
  "Draft: release checklist",
];
const projects = { id: 9, name: "Projects", role: null };
const now = Date.now();
const items = Array.from({ length: 14 }, (_, i) => {
  const [name, addr] = people[i % 10]!;
  return {
    key: `t${i}`,
    subject: subjects[i % 10]!,
    participants: [{ name, addr }],
    messageCount: i % 3 === 0 ? 3 : 1,
    snippet: "Hi there, just following up on the thing we discussed earlier this week and wanted to share the draft",
    date: new Date(now - i * 3600e3 * 7).toISOString(),
    folders: i % 4 === 0 ? [projects] : [],
    unread: i % 3 !== 1,
    starred: i % 5 === 0,
    hasAttachment: i % 4 === 2,
  };
});

const me = { name: "Karl", addr: "karl@example.com" };
const msg = (id: number, from: (typeof people)[number], unread: boolean, text: string) => ({
  id,
  from: { name: from[0], addr: from[1] },
  to: [me, { name: "Priya Shah", addr: "priya@example.com" }],
  cc: [],
  replyTo: "",
  messageId: `<m${id}@example.com>`,
  subject: "Quarterly planning notes",
  snippet: text.slice(0, 80),
  date: new Date(now - (10 - id) * 3600e3 * 5).toISOString(),
  folders: [projects],
  unread,
  starred: false,
  hasAttachment: id === 3,
  parts:
    id === 3
      ? [{ part: "2", filename: "Q1-plan-draft.pdf", contentType: "application/pdf", size: 219136, contentId: "", inline: false }]
      : [],
});

const api = new FakeApi();
api.onFolders({
  delim: "/",
  folders: [
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 40, unread: 9 },
    { id: 2, name: "Sent", parentId: null, role: "sent", total: 10, unread: 0 },
    { id: 3, name: "Drafts", parentId: null, role: "drafts", total: 2, unread: 0 },
    { id: 4, name: "Trash", parentId: null, role: "trash", total: 2, unread: 0 },
    { id: 5, name: "Junk", parentId: null, role: "junk", total: 2, unread: 0 },
    { id: 6, name: "Archive", parentId: null, role: "archive", total: 2, unread: 0 },
    { id: 9, name: "Projects", parentId: null, role: null, total: 5, unread: 1 },
  ],
});
api.onThreads("inbox", { total: 14, items } as never);
api.onThreadDetail("t0", {
  key: "t0",
  subject: "Quarterly planning notes",
  folders: [projects],
  unread: true,
  starred: true,
  hasAttachment: true,
  messages: [
    msg(1, people[1], false, "Can we settle headcount before Thursday?"),
    msg(2, people[3], false, "Sounds good. I will bring the numbers on Thursday."),
    msg(3, people[0], true, "Attaching the draft plan for Thursday."),
  ],
} as never);
api.onContacts([
  { name: "Priya Shah", addr: "priya@example.com" },
  { name: "Marcus Webb", addr: "marcus@example.com" },
  { name: "Ann Lee", addr: "ann@example.com" },
]);

const root = document.getElementById("app");
if (root !== null) {
  render(
    <App
      deps={
        {
          api,
          clock: realClock,
          allowCustomServers: true,
          signedIn: true,
          navigation: new FakeNavigation("/inbox"),
          locale: "en-US",
          timeZone: "UTC",
          eventSource: new FakeEventSourceFactory().open,
          random: browserRandom,
          confirm: new FakeConfirm().fn,
          systemTheme: browserSystemTheme(),
          viewport: browserViewport(),
        } as never
      }
      onSignedIn={() => undefined}
    />,
    root,
  );
}
