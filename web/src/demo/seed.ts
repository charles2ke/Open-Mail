// Sample data of the demo, relative to the time the page is opened.

import { addDays, diffDays, fromWall, wallTime, weekday } from "../calendarTime";
import type { Address, SpecialUse } from "../types";
import { db, iso, newId, now, type StoredCalendar, type StoredEvent } from "./db";
import { addMessage } from "./mail";

const HOUR = 3600_000;
const DAY = 24 * HOUR;

const people: Record<string, Address> = {
  sam: { name: "Sam Chen", address: "sam@example.com" },
  priya: { name: "Priya Patel", address: "priya@example.com" },
  jordan: { name: "Jordan Lee", address: "jordan@example.com" },
  maria: { name: "Maria Garcia", address: "maria.garcia@example.org" },
  news: { name: "Dev Weekly", address: "newsletter@devweekly.example" },
  billing: { name: "Cloudly Billing", address: "billing@cloudly.example" },
  airline: { name: "SkyWays", address: "no-reply@skyways.example" },
  spam: { name: "Prize Center", address: "winner@prizes.example" },
  shop: { name: "Gadget Store", address: "orders@gadgets.example" },
};

function text(name: string, mime: string, body: string) {
  return { filename: name, content_type: mime, blob: new Blob([body], { type: mime }) };
}

export function seed() {
  const t = now();
  const ago = (ms: number) => t - ms;

  // --- Folders and labels ---
  const folders: [string, SpecialUse | undefined][] = [
    ["INBOX", "inbox"],
    ["Drafts", "drafts"],
    ["Sent", "sent"],
    ["Archive", "archive"],
    ["Junk", "junk"],
    ["Trash", "trash"],
    ["Projects", undefined],
    ["Projects/Website", undefined],
    ["Receipts", undefined],
  ];
  db.mailboxes = folders.map(([name, special_use]) => ({ id: newId(), name, special_use, subscribed: true, total: 0, unread: 0, size: 0 }));
  const box = (name: string) => db.mailboxes.find((m) => m.name === name)!.id;
  db.labels = [
    { id: newId(), name: "Work", color: "#1a73e8", total: 0, unread: 0 },
    { id: newId(), name: "Personal", color: "#188038", total: 0, unread: 0 },
    { id: newId(), name: "Travel", color: "#e8710a", total: 0, unread: 0 },
  ];
  const [work, personal, travel] = db.labels.map((l) => l.id);
  const me: Address = { name: db.user.display_name, address: db.user.email };

  // --- Admin data ---
  db.domains = [
    { id: 1, name: "example.com", dkim_selector: "tito2026", created_at: iso(ago(400 * DAY)), users: 4 },
    { id: 2, name: "example.net", dkim_selector: "tito2026", created_at: iso(ago(90 * DAY)), users: 0 },
  ];
  const user = (id: number, email: string, name: string, admin: boolean, used: number, disabled = false) => ({
    id,
    domain_id: 1,
    email,
    display_name: name,
    is_admin: admin,
    disabled,
    quota_bytes: 5 * 1024 ** 3,
    created_at: iso(ago((400 - id * 30) * DAY)),
    used_bytes: used,
    two_factor: false,
  });
  db.users = [
    db.user,
    user(2, "sam@example.com", "Sam Chen", false, 812 * 1024 ** 2),
    user(3, "priya@example.com", "Priya Patel", false, 1.6 * 1024 ** 3),
    user(4, "jordan@example.com", "Jordan Lee", false, 96 * 1024 ** 2, true),
  ];
  db.aliases = [
    { id: newId(), address: "hello@example.com", user_id: 1, user_email: db.user.email, created_at: iso(ago(200 * DAY)) },
    { id: newId(), address: "design@example.com", user_id: 3, user_email: "priya@example.com", created_at: iso(ago(60 * DAY)) },
  ];
  db.sessions = [
    { id: "current", created_at: iso(ago(2 * HOUR)), last_seen_at: iso(t), expires_at: iso(t + 30 * DAY), ip: "203.0.113.7", user_agent: navigator.userAgent },
    {
      id: "phone",
      created_at: iso(ago(6 * DAY)),
      last_seen_at: iso(ago(5 * HOUR)),
      expires_at: iso(t + 24 * DAY),
      ip: "198.51.100.23",
      user_agent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1",
    },
  ];
  db.queue = [
    {
      id: newId(),
      user_id: 2,
      mail_from: "sam@example.com",
      message_id: "<deferred.1@example.com>",
      subject: "Contract draft",
      sent_copy_id: 0,
      scheduled: false,
      size: 48_213,
      created_at: iso(ago(3 * HOUR)),
      recipients: [
        {
          id: newId(),
          rcpt: "legal@slow-host.example",
          domain: "slow-host.example",
          status: "pending",
          attempts: 3,
          next_attempt_at: iso(t + 40 * 60_000),
          last_attempt_at: iso(ago(20 * 60_000)),
          last_error: "451 4.7.1 Greylisted, please try again later",
        },
      ],
    },
  ];
  const auditAt = (ms: number, actor: string, action: string, target: string, source: "web" | "imap" | "smtp" | "cli" | "system", detail = "", remote = "203.0.113.7") =>
    db.audit.push({ id: newId(), created_at: iso(ago(ms)), actor, action, target, remote, source, detail });
  auditAt(2 * HOUR, db.user.email, "login", db.user.email, "web");
  auditAt(5 * HOUR, "priya@example.com", "login", "priya@example.com", "imap", "", "198.51.100.40");
  auditAt(9 * HOUR, "unknown@example.com", "login_failed", "unknown@example.com", "smtp", "invalid credentials", "192.0.2.99");
  auditAt(2 * DAY, db.user.email, "user_update", "jordan@example.com", "web", "disabled");
  auditAt(3 * DAY, db.user.email, "alias_create", "design@example.com", "web", "for priya@example.com");
  auditAt(60 * DAY, "", "domain_create", "example.net", "cli");
  db.audit.sort((a, b) => b.created_at.localeCompare(a.created_at));

  // --- Contacts, filters and senders ---
  db.contacts = [people.sam, people.priya, people.jordan, people.maria].map((p, i) => ({
    id: newId(),
    email: p.address,
    name: p.name,
    phone: i === 0 ? "+1 555 0100" : "",
    notes: i === 0 ? "Engineering lead" : "",
    saved: i < 3,
    use_count: 10 - i,
    last_used_at: iso(ago((i + 1) * DAY)),
  }));
  db.filters = [
    {
      id: newId(),
      name: "Receipts",
      criteria: { from: "billing@cloudly.example", to: "", subject: "", has_words: "", has_attachment: false },
      actions: { skip_inbox: true, mark_read: false, star: false, label_id: 0, move_to: box("Receipts"), trash: false, never_spam: true },
      enabled: true,
    },
  ];
  db.senders = [{ address: "newsletter@devweekly.example", kind: "trusted", created_at: iso(ago(30 * DAY)) }];

  // --- Mail ---
  const inbox = box("INBOX");
  addMessage({
    mailbox: inbox,
    from: { name: "TitoMail", address: "postmaster@example.com" },
    to: [me],
    subject: "Welcome to the TitoMail demo",
    html:
      "<p>Hi Alex,</p><p>This is a demo of TitoMail's web interface. It runs entirely in your browser with made-up sample data:</p>" +
      "<ul><li>Read, star, label, archive and search mail.</li><li>Write and send messages. Nothing really leaves your browser, but Sam and Priya reply to you.</li>" +
      "<li>Plan your week in the calendar and answer invitations.</li><li>Look around the settings and the admin pages.</li></ul>" +
      "<p>Everything is reset when you reload the page.</p><p>The TitoMail team</p>",
    at: ago(6 * DAY),
    seen: true,
  });

  const plan = addMessage({
    mailbox: inbox,
    from: people.sam,
    to: [me],
    cc: [people.priya],
    subject: "Q3 launch plan",
    html:
      "<p>Hi Alex,</p><p>Here's a first cut of the Q3 launch plan. The big items are:</p>" +
      "<ol><li>Finish the new onboarding flow</li><li>Migrate the remaining customers to the new storage</li><li>Launch the redesigned website</li></ol>" +
      "<p>Can you take a look before Thursday?</p><p>Thanks,<br>Sam</p>",
    at: ago(26 * HOUR),
    seen: true,
    labels: [work],
  });
  const planReply = addMessage({
    mailbox: box("Sent"),
    from: me,
    to: [people.sam],
    cc: [people.priya],
    subject: "Re: Q3 launch plan",
    html:
      "<p>Looks good to me. I'd move the storage migration first, since onboarding depends on it.</p><p>Alex</p>" +
      `<blockquote class="tm_quote"><p>Hi Alex,</p><p>Here's a first cut of the Q3 launch plan.</p></blockquote>`,
    at: ago(25 * HOUR),
    seen: true,
    inReplyTo: plan,
    labels: [work],
  });
  plan.answered = true;
  addMessage({
    mailbox: inbox,
    from: people.sam,
    to: [me],
    cc: [people.priya],
    subject: "Re: Q3 launch plan",
    html:
      "<p>Good call, I've swapped them. I'll share the updated timeline in our 1:1.</p><p>Sam</p>" +
      `<blockquote class="tm_quote"><p>Looks good to me. I'd move the storage migration first, since onboarding depends on it.</p></blockquote>`,
    at: ago(3 * HOUR),
    inReplyTo: planReply,
    labels: [work],
  });

  addMessage({
    mailbox: inbox,
    from: people.priya,
    to: [me],
    subject: "Website mockups",
    html:
      "<p>Hey Alex,</p><p>I've attached the notes for the new homepage and pricing page mockups. " +
      "The main change is a simpler hero section with a single call to action.</p><p>Let me know what you think!</p><p>Priya</p>",
    at: ago(50 * 60_000),
    flagged: true,
    labels: [work],
    attachments: [
      text(
        "mockup-notes.txt",
        "text/plain",
        "Homepage\n- One headline, one button\n- Customer logos below the fold\n\nPricing\n- Three plans side by side\n- Yearly/monthly switch\n",
      ),
    ],
  });

  // An invitation to a meeting tomorrow afternoon.
  const zone = db.settings.calendar.time_zone;
  const today = wallTime(t, zone).day;
  const at = (dayOffset: number, minutes: number) => fromWall(addDays(today, dayOffset), minutes, zone);
  // The day offset of the nth working day from today.
  const workday = (n: number) => {
    let d = today;
    while (n > 0) {
      d = addDays(d, 1);
      if (weekday(d) !== 0 && weekday(d) !== 6) n--;
    }
    return diffDays(d, today);
  };

  const defaultCal: StoredCalendar = {
    id: newId(),
    owner_email: db.user.email,
    owner_name: db.user.display_name,
    name: db.user.display_name,
    color: "#1a73e8",
    description: "",
    is_default: true,
    holiday_region: "",
    role: "owner",
    created_at: iso(ago(400 * DAY)),
    can_edit: true,
    has_feed: false,
    shares: [{ email: "sam@example.com", name: "Sam Chen", role: "read" }],
  };
  const personalCal: StoredCalendar = {
    ...defaultCal,
    id: newId(),
    name: "Personal",
    color: "#33b679",
    is_default: false,
    shares: [],
  };
  const teamCal: StoredCalendar = {
    ...defaultCal,
    id: newId(),
    owner_email: "sam@example.com",
    owner_name: "Sam Chen",
    name: "Engineering team",
    color: "#8e24aa",
    description: "Releases and team events",
    is_default: false,
    role: "write",
    shares: [],
  };
  db.calendars = [defaultCal, personalCal, teamCal];

  const event = (o: Partial<StoredEvent> & Pick<StoredEvent, "calendar_id" | "title" | "start" | "end">): StoredEvent => {
    const e: StoredEvent = {
      id: newId(),
      uid: `${newId()}@example.com`,
      kind: "event",
      description: "",
      location: "",
      all_day: false,
      time_zone: o.all_day ? "" : zone,
      rrule: "",
      busy: true,
      status: "confirmed",
      organizer: "",
      organizer_name: "",
      invited_as: "",
      guests: [],
      oof_decline: "",
      oof_message: "",
      oof_reply: false,
      exdates: [],
      ...o,
    };
    db.events.push(e);
    return e;
  };
  event({ calendar_id: defaultCal.id, title: "Team standup", start: at(-14, 9 * 60 + 30), end: at(-14, 9 * 60 + 45), rrule: "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR", location: "Meet" });
  event({
    calendar_id: defaultCal.id,
    title: "1:1 with Sam",
    start: at(-7, 14 * 60),
    end: at(-7, 14 * 60 + 30),
    rrule: "FREQ=WEEKLY",
    organizer: db.user.email,
    organizer_name: db.user.display_name,
    guests: [{ email: "sam@example.com", name: "Sam Chen", status: "accepted", optional: false }],
  });
  event({ calendar_id: personalCal.id, title: "Dentist", start: at(workday(2), 8 * 60), end: at(workday(2), 9 * 60), location: "Smile Dental, 12 Main St" });
  event({ calendar_id: personalCal.id, title: "Weekend hike", start: dayStartUTC(today, 5), end: dayStartUTC(today, 6), all_day: true, busy: false });
  event({ calendar_id: teamCal.id, title: "Team offsite", start: dayStartUTC(today, 9), end: dayStartUTC(today, 11), all_day: true, location: "Lakeside Lodge" });
  event({ calendar_id: teamCal.id, title: "Release 2.4", start: at(workday(3), 16 * 60), end: at(workday(3), 16 * 60 + 30) });

  const review = event({
    calendar_id: defaultCal.id,
    title: "Design review: new website",
    description: "Let's go through Priya's mockups together.",
    location: "Room 4B",
    start: at(workday(1), 15 * 60),
    end: at(workday(1), 16 * 60),
    organizer: people.jordan.address,
    organizer_name: people.jordan.name,
    invited_as: db.user.email,
    my_status: "needs-action",
    guests: [
      { email: people.priya.address, name: people.priya.name, status: "accepted", optional: false },
      { email: db.user.email, name: db.user.display_name, status: "needs-action", optional: false },
    ],
  });
  const invite = addMessage({
    mailbox: inbox,
    from: people.jordan,
    to: [me, people.priya],
    subject: "Invitation: Design review: new website",
    html: "<p>Jordan Lee has invited you to <b>Design review: new website</b>.</p><p>Let's go through Priya's mockups together.</p>",
    at: ago(2 * HOUR),
    labels: [work],
    attachments: [text("invite.ics", "text/calendar", `BEGIN:VCALENDAR\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:${review.uid}\r\nSUMMARY:${review.title}\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n`)],
  });
  invite.inviteEventId = review.id;

  const newsletter = addMessage({
    mailbox: inbox,
    from: people.news,
    to: [me],
    subject: "Dev Weekly #212: Faster builds, smaller bundles",
    html:
      `<div style="max-width:560px;margin:auto;font-family:Georgia,serif"><h1 style="color:#1a73e8">Dev Weekly</h1>` +
      "<h2>Faster builds, smaller bundles</h2><p>This week: how three teams cut their build times in half, a look at modern CSS features, and a roundup of new releases.</p>" +
      "<h3>In this issue</h3><ul><li>Incremental builds in practice</li><li>CSS nesting and container queries</li><li>Release notes you might have missed</li></ul>" +
      `<p style="color:#5f6368;font-size:12px">You're receiving this because you subscribed to Dev Weekly.</p></div>`,
    at: ago(9 * HOUR),
  });
  newsletter.unsubscribe = "https://devweekly.example/unsubscribe";
  newsletter.auth = { spf: "pass", dkim: "pass", dmarc: "pass", mailed_by: "devweekly.example", signed_by: "devweekly.example" };

  addMessage({
    mailbox: box("Receipts"),
    from: people.billing,
    to: [me],
    subject: "Your invoice for this month",
    text: "Hi Alex,\n\nYour invoice of $24.00 for the Team plan is attached.\n\nThanks for using Cloudly!",
    at: ago(2 * DAY),
    attachments: [text("invoice.txt", "text/plain", "INVOICE\n\nTeam plan ............ $24.00\nTotal ................ $24.00\n")],
  });
  addMessage({
    mailbox: inbox,
    from: people.maria,
    to: [me],
    subject: "Hike this weekend?",
    text: "Hi Alex!\n\nAre you still up for the hike on Saturday? I was thinking we leave at 8 and take the lake trail.\n\nMaria",
    at: ago(30 * HOUR),
    labels: [personal],
  });
  addMessage({
    mailbox: box("Archive"),
    from: people.airline,
    to: [me],
    subject: "Your flight confirmation: SFO → JFK",
    html: "<p>Thanks for booking with SkyWays.</p><table border=1 cellpadding=6 style=\"border-collapse:collapse\"><tr><th>Flight</th><th>From</th><th>To</th></tr><tr><td>SW 214</td><td>SFO</td><td>JFK</td></tr></table>",
    at: ago(12 * DAY),
    seen: true,
    labels: [travel],
  });
  addMessage({
    mailbox: box("Projects/Website"),
    from: people.priya,
    to: [me],
    subject: "Color palette options",
    text: "Here are the three palettes we discussed. I'm leaning towards the second one.\n\nPriya",
    at: ago(8 * DAY),
    seen: true,
    labels: [work],
  });
  addMessage({
    mailbox: box("Junk"),
    from: people.spam,
    to: [me],
    subject: "Congratulations!!! You have WON",
    text: "Click here to claim your prize now!",
    at: ago(4 * HOUR),
  });
  addMessage({
    mailbox: box("Trash"),
    from: people.shop,
    to: [me],
    subject: "Your order has shipped",
    text: "Your order #10293 is on its way.",
    at: ago(4 * DAY),
    seen: true,
  });
  const draft = addMessage({
    mailbox: box("Drafts"),
    from: me,
    to: [people.jordan],
    subject: "Offsite agenda",
    html: "<p>Hi Jordan,</p><p>Some ideas for the offsite agenda:</p>",
    at: ago(5 * HOUR),
    seen: true,
    draft: true,
  });
  draft.compose = { from: db.user.email, to: [people.jordan], cc: [], bcc: [], subject: draft.subject, html: draft.html, attachments: [] };
}

/** Midnight UTC of the day n days after day, the start of all-day events. */
function dayStartUTC(day: string, n: number): number {
  return Date.parse(`${addDays(day, n)}T00:00:00Z`);
}
