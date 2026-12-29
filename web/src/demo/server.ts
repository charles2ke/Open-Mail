// The API of the demo: answers the requests the web interface makes to the
// server, from the in-memory data.

import type { Alias, AppPassword, AuditPage, Contact, DNSRecord, Domain, Filter, PartStatus, Quarantined, SessionInfo, Settings, SpamFilter, SpamSettings, Thread, Upload, User, WebSession } from "../types";
import * as cal from "./calendar";
import { audit, db, hostname, iso, myAddresses, newId, now, publish, version } from "./db";
import { HttpError } from "./http";
import * as mail from "./mail";

/** The largest attachment the demo accepts, like the server's default. */
export const maxUpload = 25 * 1024 * 1024;

interface Req {
  url: URL;
  params: Record<string, string>;
  query: URLSearchParams;
  body: any;
  blob: Blob | null;
}

type Handler = (r: Req) => unknown;

const routes: { method: string; pattern: RegExp; keys: string[]; handler: Handler }[] = [];

function route(spec: string, handler: Handler) {
  const [method, path] = spec.split(" ");
  const keys: string[] = [];
  const pattern = new RegExp(
    "^" +
      path.replace(/[.*+?^$()|[\]\\]/g, "\\$&").replace(/\{(\w+)\}/g, (_, k: string) => {
        keys.push(k);
        return "([^/]+)";
      }) +
      "$",
  );
  routes.push({ method, pattern, keys, handler });
}

const id = (r: Req, key = "id") => {
  const n = Number(r.params[key]);
  if (!Number.isInteger(n) || n <= 0) throw new HttpError(400, `invalid ${key}`);
  return n;
};

const noContent = () => new Response(null, { status: 204 });

function requireAdmin() {
  if (!db.user.is_admin) throw new HttpError(403, "forbidden");
}

// --- Session ---

function sessionInfo(): SessionInfo {
  if (!db.signedIn) return { authenticated: false, setup_required: false, hostname, version, max_upload_bytes: maxUpload };
  return {
    authenticated: true,
    setup_required: false,
    user: userView(db.user),
    settings: db.settings,
    csrf_token: "demo",
    addresses: myAddresses(),
    hostname,
    version,
    max_upload_bytes: maxUpload,
  };
}

function userView(u: User): User {
  if (u.id !== db.user.id) return { ...u };
  return { ...u, used_bytes: db.messages.filter((m) => !m.deleted).reduce((n, m) => n + m.size, 0) };
}

route("GET /api/session", () => sessionInfo());
route("POST /api/login", () => {
  // Any email address and password sign in to the demo's account.
  db.signedIn = true;
  audit("login", db.user.email);
  return sessionInfo();
});
route("POST /api/setup", () => {
  throw new HttpError(400, "the demo is already set up");
});
route("POST /api/logout", () => {
  db.signedIn = false;
  return {};
});

// --- Folders and labels ---

route("GET /api/mailboxes", () => mail.mailboxCounts());
route("POST /api/mailboxes", (r) => {
  const name = cleanFolderName(r.body.name);
  if (db.mailboxes.some((m) => m.name === name)) throw new HttpError(409, "a folder with this name already exists");
  const mb = { id: newId(), name, subscribed: true, total: 0, unread: 0, size: 0 };
  db.mailboxes.push(mb);
  publish({ mailboxes: true });
  return json(mb, 201);
});
route("PATCH /api/mailboxes/{id}", (r) => {
  const mb = db.mailboxes.find((m) => m.id === id(r));
  if (!mb) throw new HttpError(404, "not found");
  if (typeof r.body.name === "string") {
    if (mb.special_use) throw new HttpError(400, "system folders cannot be renamed");
    const name = cleanFolderName(r.body.name);
    if (name !== mb.name && db.mailboxes.some((m) => m.name === name)) throw new HttpError(409, "a folder with this name already exists");
    if (name.startsWith(mb.name + "/")) throw new HttpError(400, "a folder can't be moved into itself");
    for (const sub of db.mailboxes) if (sub.name.startsWith(mb.name + "/")) sub.name = name + sub.name.slice(mb.name.length);
    mb.name = name;
  }
  if (typeof r.body.subscribed === "boolean") mb.subscribed = r.body.subscribed;
  publish({ mailboxes: true });
  return mail.mailboxCounts().find((m) => m.id === mb.id);
});
route("DELETE /api/mailboxes/{id}", (r) => {
  const mb = db.mailboxes.find((m) => m.id === id(r));
  if (!mb) throw new HttpError(404, "not found");
  if (mb.special_use) throw new HttpError(400, "system folders cannot be deleted");
  const tree = db.mailboxes.filter((m) => m.id === mb.id || m.name.startsWith(mb.name + "/"));
  const ids = tree.map((m) => m.id);
  db.mailboxes = db.mailboxes.filter((m) => !ids.includes(m.id));
  for (const m of db.messages) if (ids.includes(m.mailbox_id)) m.deleted = true;
  publish({ mailboxes: true, messages: true });
  return noContent();
});
route("POST /api/mailboxes/{id}/empty", (r) => {
  const mb = db.mailboxes.find((m) => m.id === id(r));
  if (!mb) throw new HttpError(404, "not found");
  if (mb.special_use !== "trash" && mb.special_use !== "junk") throw new HttpError(400, "only Trash and Junk can be emptied");
  let deleted = 0;
  for (const m of db.messages) {
    if (m.mailbox_id === mb.id && !m.deleted) {
      m.deleted = true;
      deleted++;
    }
  }
  publish({ mailboxes: true, messages: true });
  return { deleted };
});

function cleanFolderName(v: unknown): string {
  const name = String(v ?? "")
    .split("/")
    .map((s) => s.trim())
    .join("/");
  if (!name || name.split("/").some((s) => !s)) throw new HttpError(400, "the folder needs a name");
  if (name.toUpperCase() === "INBOX") throw new HttpError(409, "a folder with this name already exists");
  return name;
}

route("GET /api/labels", () => mail.labelCounts());
route("POST /api/labels", (r) => {
  const name = String(r.body.name ?? "").trim();
  if (!name) throw new HttpError(400, "the label needs a name");
  if (db.labels.some((l) => l.name.toLowerCase() === name.toLowerCase())) throw new HttpError(409, "a label with this name already exists");
  const l = { id: newId(), name, color: String(r.body.color ?? ""), total: 0, unread: 0 };
  db.labels.push(l);
  publish({ mailboxes: true });
  return json(l, 201);
});
route("PATCH /api/labels/{id}", (r) => {
  const l = db.labels.find((x) => x.id === id(r));
  if (!l) throw new HttpError(404, "not found");
  if (typeof r.body.name === "string") {
    const name = r.body.name.trim();
    if (!name) throw new HttpError(400, "the label needs a name");
    l.name = name;
  }
  if (typeof r.body.color === "string") l.color = r.body.color;
  publish({ mailboxes: true, messages: true });
  return mail.labelCounts().find((x) => x.id === l.id);
});
route("DELETE /api/labels/{id}", (r) => {
  const lid = id(r);
  db.labels = db.labels.filter((l) => l.id !== lid);
  for (const m of db.messages) m.labels = (m.labels ?? []).filter((x) => x !== lid);
  publish({ mailboxes: true, messages: true });
  return noContent();
});

// --- Mail ---

route("GET /api/conversations", (r) => mail.listConversations(r.query));
route("GET /api/threads/{id}", (r) => {
  const msgs = mail.threadMessages(id(r), r.query.get("trash") === "1");
  if (!msgs.length) throw new HttpError(404, "not found");
  const t: Thread = { thread_id: id(r), subject: msgs[0].subject, messages: msgs.map(mail.toMessage) };
  return t;
});
route("GET /api/messages/{id}", (r) => {
  const m = mail.getMessage(id(r));
  return mail.messageView(m, cal.inviteOf(m));
});
route("GET /api/messages/{id}/raw", (r) => fileResponse(file(r.url)!));
route("GET /api/messages/{id}/attachments/{part}", (r) => fileResponse(file(r.url)!));
route("GET /api/messages/{id}/compose", (r) => mail.composeFrom(id(r), r.query.get("mode") ?? "reply"));
route("POST /api/messages/actions", (r) => mail.messageActions(r.body));
route("POST /api/threads/actions", (r) => mail.threadActions(r.body));
route("POST /api/messages/{id}/invite", (r) => cal.answerInvite(mail.getMessage(id(r)), r.body.status as PartStatus | "", String(r.body.comment ?? "")));
route("POST /api/messages/{id}/secure/revoke", (r) => {
  const m = mail.getMessage(id(r));
  if (!m.secure) throw new HttpError(404, "not found");
  m.secure.expires_at = iso(now());
  publish({ messages: true });
  return {};
});
route("GET /api/secure/{token}", () => {
  throw new HttpError(404, "this secure message doesn't exist or has expired");
});
route("POST /api/secure/{token}/open", () => {
  throw new HttpError(404, "this secure message doesn't exist or has expired");
});

route("GET /api/drafts/{id}", (r) => mail.getDraft(id(r)));
route("POST /api/drafts", (r) => mail.saveDraft(r.body));
route("POST /api/send", (r) => mail.send(r.body));
route("GET /api/outbox", () => db.queue.filter((e) => e.user_id === db.user.id));
route("POST /api/outbox/{id}/cancel", (r) => mail.cancelSend(id(r)));

/** Stores a file uploaded for an attachment. */
export function upload(file: File): Upload {
  if (file.size > maxUpload) throw new HttpError(413, "The file is too large");
  const u = { id: crypto.randomUUID(), blob: file, filename: file.name, content_type: file.type || "application/octet-stream" };
  db.uploads.set(u.id, u);
  return { id: u.id, filename: u.filename, content_type: u.content_type, size: file.size, created_at: iso(now()) };
}

// --- Contacts ---

route("GET /api/contacts", (r) => {
  const q = (r.query.get("q") ?? "").toLowerCase();
  const saved = r.query.get("saved") === "1";
  return db.contacts
    .filter((c) => (!saved || c.saved) && (!q || c.email.includes(q) || c.name.toLowerCase().includes(q)))
    .sort((a, b) => (a.name || a.email).localeCompare(b.name || b.email));
});
const saveContact: Handler = (r) => {
  const body = r.body as Partial<Contact>;
  const email = String(body.email ?? "").trim().toLowerCase();
  if (!/^[^@\s]+@[^@\s]+$/.test(email)) throw new HttpError(400, "enter a valid email address");
  let c = r.params.id ? db.contacts.find((x) => x.id === id(r)) : db.contacts.find((x) => x.email === email);
  if (r.params.id && !c) throw new HttpError(404, "not found");
  if (db.contacts.some((x) => x.email === email && x !== c)) throw new HttpError(409, "a contact with this address already exists");
  if (!c) {
    c = { id: newId(), email, name: "", phone: "", notes: "", saved: true, use_count: 0, last_used_at: iso(now()) };
    db.contacts.push(c);
  }
  Object.assign(c, { email, name: body.name ?? c.name, phone: body.phone ?? c.phone, notes: body.notes ?? c.notes, saved: true });
  return c;
};
route("POST /api/contacts", saveContact);
route("PUT /api/contacts/{id}", saveContact);
route("DELETE /api/contacts/{id}", (r) => {
  db.contacts = db.contacts.filter((c) => c.id !== id(r));
  return noContent();
});
route("GET /api/autocomplete", (r) => {
  const q = (r.query.get("q") ?? "").trim().toLowerCase();
  if (!q) return [];
  return db.contacts
    .filter((c) => c.email.includes(q) || c.name.toLowerCase().includes(q))
    .sort((a, b) => b.use_count - a.use_count)
    .slice(0, 8)
    .map((c) => ({ name: c.name, address: c.email }));
});

// --- Settings and account ---

route("GET /api/settings", () => db.settings);
route("PUT /api/settings", (r) => {
  const s = r.body as Settings;
  if (s.page_size < 10 || s.page_size > 200) throw new HttpError(400, "page size must be between 10 and 200");
  db.settings = s;
  return db.settings;
});
route("PATCH /api/account", (r) => {
  const name = String(r.body.display_name ?? "").trim();
  if (name.length > 100) throw new HttpError(400, "the name is too long");
  db.user.display_name = name;
  return userView(db.user);
});
route("POST /api/account/password", (r) => {
  if (!r.body.current) throw new HttpError(403, "the current password is wrong");
  if (String(r.body.new ?? "").length < 8) throw new HttpError(400, "the new password must have at least 8 characters");
  audit("password_change", db.user.email);
  return noContent();
});
let appPasswords: AppPassword[] = [];
const demoCode = (n: number) => Array.from(crypto.getRandomValues(new Uint8Array(n * 4)), (b, i) => (i && i % 4 === 0 ? "-" : "") + "abcdefghijklmnopqrstuvwxyz234567"[b % 32]).join("");
const spamFilter = { spam: 14, ham: 32 };
const spamFilterView = (): SpamFilter => ({
  ...spamFilter,
  required: 10,
  ready: spamFilter.spam >= 10 && spamFilter.ham >= 10,
  enabled: spamSettings.enabled,
});
route("GET /api/spam", spamFilterView);
route("POST /api/spam/train", () => {
  Object.assign(spamFilter, { spam: Math.max(spamFilter.spam, 14), ham: Math.max(spamFilter.ham, 32) });
  return spamFilterView();
});
route("DELETE /api/spam", () => {
  Object.assign(spamFilter, { spam: 0, ham: 0 });
  return spamFilterView();
});

route("GET /api/account/2fa", () => ({ enabled: false, recovery_codes: 0 }));
route("POST /api/account/2fa/setup", () => {
  throw new HttpError(400, "two-factor authentication isn't available in the demo");
});
route("GET /api/account/app-passwords", () => appPasswords);
route("POST /api/account/app-passwords", (r) => {
  const name = String(r.body.name ?? "").trim();
  if (!name) throw new HttpError(400, "the app password needs a name");
  const p = { id: newId(), name, created_at: iso(now()), last_used_at: null };
  appPasswords = [p, ...appPasswords];
  audit("app_password.create", db.user.email);
  return json({ app_password: p, secret: demoCode(5) }, 201);
});
route("DELETE /api/account/app-passwords/{id}", (r) => {
  appPasswords = appPasswords.filter((p) => p.id !== id(r));
  return noContent();
});
const sessionView = (): WebSession[] => db.sessions.map((s) => ({ ...s, current: s.id === "current" }));
route("GET /api/account/sessions", () => sessionView());
route("DELETE /api/account/sessions", () => {
  const ended = db.sessions.length - 1;
  db.sessions = db.sessions.filter((s) => s.id === "current");
  return { ended };
});
route("DELETE /api/account/sessions/{id}", (r) => {
  if (r.params.id === "current") throw new HttpError(400, "sign out to end this session");
  db.sessions = db.sessions.filter((s) => s.id !== r.params.id);
  return noContent();
});
route("GET /api/account/aliases", () => db.aliases.filter((a) => a.user_id === db.user.id));

route("GET /api/filters", () => db.filters);
const saveFilter: Handler = (r) => {
  const f = r.body as Filter;
  const c = f.criteria;
  if (!c.from && !c.to && !c.subject && !c.has_words && !c.has_attachment) throw new HttpError(400, "the filter needs at least one criterion");
  if (r.params.id) {
    const i = db.filters.findIndex((x) => x.id === id(r));
    if (i < 0) throw new HttpError(404, "not found");
    db.filters[i] = { ...f, id: id(r) };
    return db.filters[i];
  }
  const nf = { ...f, id: newId() };
  db.filters.push(nf);
  return json(nf, 201);
};
route("POST /api/filters", saveFilter);
route("PUT /api/filters/{id}", saveFilter);
route("DELETE /api/filters/{id}", (r) => {
  db.filters = db.filters.filter((f) => f.id !== id(r));
  return noContent();
});

route("GET /api/senders", () => db.senders);
route("POST /api/senders", (r) => {
  const address = String(r.body.address ?? "").trim().toLowerCase();
  if (!address) throw new HttpError(400, "enter an address or domain");
  db.senders = db.senders.filter((s) => s.address !== address);
  db.senders.push({ address, kind: r.body.kind === "blocked" ? "blocked" : "trusted", created_at: iso(now()) });
  publish({ messages: true });
  return {};
});
route("DELETE /api/senders", (r) => {
  const address = (r.query.get("address") ?? "").toLowerCase();
  db.senders = db.senders.filter((s) => s.address !== address);
  publish({ messages: true });
  return noContent();
});

// --- Calendars ---

route("GET /api/calendars", () => db.calendars.map(cal.calendarView));
route("POST /api/calendars", (r) => json(cal.createCalendar(r.body), 201));
route("PATCH /api/calendars/{id}", (r) => cal.updateCalendar(id(r), r.body));
route("DELETE /api/calendars/{id}", (r) => (cal.deleteCalendar(id(r)), noContent()));
route("GET /api/calendars/{id}/sharing", (r) => cal.sharing(id(r)));
route("PUT /api/calendars/{id}/shares", (r) => cal.share(id(r), String(r.body.email ?? ""), r.body.role));
route("DELETE /api/calendars/{id}/shares/{email}", (r) => cal.unshare(id(r), decodeURIComponent(r.params.email)));
route("POST /api/calendars/{id}/feed", (r) => cal.setFeed(id(r), !!r.body.enabled));
route("POST /api/calendars/{id}/import", async (r) => cal.importCalendar(id(r), r.blob ?? new Blob()));
route("GET /api/calendars/{id}/export", (r) => fileResponse(file(r.url)!));
route("GET /api/holidays/regions", () => cal.holidayRegions.map(({ code, name }) => ({ code, name })));
route("GET /api/calendar/events", (r) => cal.listEvents(r.query));
route("POST /api/calendar/events", (r) => json(cal.createEvent(r.body), 201));
route("GET /api/calendar/events/{id}", (r) => cal.eventJSON(id(r), r.query.get("instance")));
route("PUT /api/calendar/events/{id}", (r) => cal.updateEvent(id(r), r.body, scopeOf(r), r.query.get("instance")));
route("DELETE /api/calendar/events/{id}", (r) => (cal.deleteEvent(id(r), scopeOf(r), r.query.get("instance")), noContent()));
route("POST /api/calendar/events/{id}/rsvp", (r) => cal.rsvp(id(r), r.body.status, r.query.get("instance")));

function scopeOf(r: Req) {
  const s = r.query.get("scope") ?? "all";
  if (s !== "all" && s !== "this" && s !== "following") throw new HttpError(400, "scope must be all, this or following");
  return s;
}

// --- Admin ---

route("GET /api/admin/overview", () => {
  requireAdmin();
  const recipients = db.queue.flatMap((e) => e.recipients ?? []).filter((r) => r.status === "pending");
  return {
    hostname,
    version,
    users: db.users.length,
    domains: db.domains.length,
    storage_bytes: db.users.reduce((n, u) => n + userView(u).used_bytes, 0),
    queue_pending: recipients.filter((r) => r.attempts === 0).length,
    queue_deferred: recipients.filter((r) => r.attempts > 0).length,
    ports: { smtp: 25, submission: 587, submissions: 465, imap: 143, imaps: 993 },
  };
});
const domainView = (d: Domain): Domain => ({ ...d, users: db.users.filter((u) => u.domain_id === d.id).length });
route("GET /api/admin/domains", () => (requireAdmin(), db.domains.map(domainView)));
route("POST /api/admin/domains", (r) => {
  requireAdmin();
  const name = String(r.body.name ?? "").trim().toLowerCase().replace(/\.$/, "");
  if (!/^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$/.test(name)) throw new HttpError(400, "enter a domain name like example.com");
  if (db.domains.some((d) => d.name === name)) throw new HttpError(409, "this domain already exists");
  const d: Domain = { id: newId(), name, dkim_selector: "tito2026", created_at: iso(now()), users: 0 };
  db.domains.push(d);
  audit("domain_create", name);
  return json(d, 201);
});
route("DELETE /api/admin/domains/{id}", (r) => {
  requireAdmin();
  const d = db.domains.find((x) => x.id === id(r));
  if (!d) throw new HttpError(404, "not found");
  if (domainView(d).users > 0) throw new HttpError(400, "the domain still has users");
  db.domains = db.domains.filter((x) => x !== d);
  audit("domain_delete", d.name);
  return noContent();
});
route("GET /api/admin/domains/{id}/dns", (r) => {
  requireAdmin();
  const d = db.domains.find((x) => x.id === id(r));
  if (!d) throw new HttpError(404, "not found");
  const check = r.query.get("check") === "1";
  const rec = (type: string, name: string, value: string, purpose: string, required = true): DNSRecord => ({
    type,
    name,
    value,
    purpose,
    required,
    status: check ? "ok" : "unchecked",
    found: check ? [value] : null,
  });
  const dkim = "v=DKIM1; k=ed25519; p=" + btoa(d.name.padEnd(32, "#")).slice(0, 43) + "=";
  const records = [
    rec("A", hostname, "203.0.113.10", "The address of the mail server"),
    rec("AAAA", hostname, "2001:db8::10", "The IPv6 address of the mail server", false),
    rec("PTR", "203.0.113.10", hostname + ".", "Reverse DNS of the server's address; set it at your hosting provider"),
    rec("MX", d.name, `10 ${hostname}.`, "Where other servers deliver mail for the domain"),
    rec("TXT", d.name, "v=spf1 mx -all", "SPF: which servers may send mail for the domain"),
    rec("TXT", `${d.dkim_selector}._domainkey.${d.name}`, dkim, "DKIM: the key that signs outgoing mail"),
    rec("TXT", `_dmarc.${d.name}`, "v=DMARC1; p=quarantine; adkim=r; aspf=r", "DMARC: what to do with mail that fails SPF and DKIM"),
    rec("CNAME", `autoconfig.${d.name}`, hostname + ".", "Lets mail apps find their settings", false),
    rec("SRV", `_imaps._tcp.${d.name}`, `0 1 993 ${hostname}.`, "Lets mail apps find the IMAP server", false),
    rec("SRV", `_submissions._tcp.${d.name}`, `0 1 465 ${hostname}.`, "Lets mail apps find the SMTP server", false),
  ];
  return { domain: domainView(d), hostname, records };
});
route("GET /api/admin/users", () => (requireAdmin(), db.users.map(userView)));
route("POST /api/admin/users", (r) => {
  requireAdmin();
  const email = String(r.body.email ?? "").trim().toLowerCase();
  const domain = db.domains.find((d) => d.name === email.split("@")[1]);
  if (!/^[^@\s]+@[^@\s]+$/.test(email)) throw new HttpError(400, "enter an email address");
  if (!domain) throw new HttpError(400, "add the domain first");
  if (db.users.some((u) => u.email === email) || db.aliases.some((a) => a.address === email)) throw new HttpError(409, "this address is already in use");
  if (String(r.body.password ?? "").length < 8) throw new HttpError(400, "the password must have at least 8 characters");
  const u: User = {
    id: newId(),
    domain_id: domain.id,
    email,
    display_name: String(r.body.display_name ?? ""),
    is_admin: !!r.body.is_admin,
    disabled: false,
    quota_bytes: Number(r.body.quota_bytes) || 0,
    created_at: iso(now()),
    used_bytes: 0,
    two_factor: false,
  };
  db.users.push(u);
  audit("user_create", email);
  return json(u, 201);
});
route("PATCH /api/admin/users/{id}", (r) => {
  requireAdmin();
  const u = db.users.find((x) => x.id === id(r));
  if (!u) throw new HttpError(404, "not found");
  const b = r.body;
  if (u.id === db.user.id && (b.is_admin === false || b.disabled === true)) throw new HttpError(400, "you can't remove your own admin access");
  if (typeof b.display_name === "string") u.display_name = b.display_name;
  if (typeof b.is_admin === "boolean") u.is_admin = b.is_admin;
  if (typeof b.disabled === "boolean") u.disabled = b.disabled;
  if (typeof b.quota_bytes === "number") u.quota_bytes = b.quota_bytes;
  if (typeof b.password === "string" && b.password.length < 8) throw new HttpError(400, "the password must have at least 8 characters");
  audit("user_update", u.email);
  return userView(u);
});
route("DELETE /api/admin/users/{id}", (r) => {
  requireAdmin();
  if (id(r) === db.user.id) throw new HttpError(400, "you can't delete your own account");
  const u = db.users.find((x) => x.id === id(r));
  if (!u) throw new HttpError(404, "not found");
  db.users = db.users.filter((x) => x !== u);
  db.aliases = db.aliases.filter((a) => a.user_id !== u.id);
  audit("user_delete", u.email);
  return noContent();
});
route("POST /api/admin/users/{id}/signout", (r) => {
  requireAdmin();
  if (!db.users.some((u) => u.id === id(r))) throw new HttpError(404, "not found");
  return { ended: id(r) === db.user.id ? 0 : 1 };
});
route("GET /api/admin/aliases", () => (requireAdmin(), db.aliases));
route("POST /api/admin/aliases", (r) => {
  requireAdmin();
  const address = String(r.body.address ?? "").trim().toLowerCase();
  const u = db.users.find((x) => x.id === Number(r.body.user_id));
  if (!/^[^@\s]+@[^@\s]+$/.test(address)) throw new HttpError(400, "enter an email address");
  if (!db.domains.some((d) => d.name === address.split("@")[1])) throw new HttpError(400, "add the domain first");
  if (!u) throw new HttpError(400, "choose a user");
  if (db.users.some((x) => x.email === address) || db.aliases.some((a) => a.address === address)) throw new HttpError(409, "this address is already in use");
  const a: Alias = { id: newId(), address, user_id: u.id, user_email: u.email, created_at: iso(now()) };
  db.aliases.push(a);
  audit("alias_create", address, `for ${u.email}`);
  return json(a, 201);
});
route("DELETE /api/admin/aliases/{id}", (r) => {
  requireAdmin();
  const a = db.aliases.find((x) => x.id === id(r));
  if (!a) throw new HttpError(404, "not found");
  db.aliases = db.aliases.filter((x) => x !== a);
  audit("alias_delete", a.address);
  return noContent();
});
route("GET /api/admin/queue", () => (requireAdmin(), db.queue));
route("POST /api/admin/queue/{id}/retry", (r) => {
  requireAdmin();
  const e = db.queue.find((x) => x.id === id(r));
  if (!e) throw new HttpError(404, "not found");
  for (const rc of e.recipients ?? []) if (rc.status === "pending") rc.next_attempt_at = iso(now());
  return {};
});
route("DELETE /api/admin/queue/{id}", (r) => {
  requireAdmin();
  const e = db.queue.find((x) => x.id === id(r));
  if (!e) throw new HttpError(404, "not found");
  db.queue = db.queue.filter((x) => x !== e);
  audit("queue_delete", e.mail_from, e.subject);
  return noContent();
});
let spamSettings: SpamSettings = { enabled: true, threshold: 5 };
route("GET /api/admin/spam", () => (requireAdmin(), spamSettings));
route("PUT /api/admin/spam", (r) => {
  requireAdmin();
  const threshold = Number(r.body.threshold);
  if (!(threshold >= 1 && threshold <= 20)) throw new HttpError(400, "the threshold must be between 1 and 20");
  spamSettings = { enabled: !!r.body.enabled, threshold };
  audit("spam.settings", "", spamSettings.enabled ? `threshold ${threshold.toFixed(1)}` : "off");
  return spamSettings;
});
let quarantine: Quarantined[] = [
  {
    id: newId(),
    created_at: iso(now() - 5 * 3600_000),
    virus: "Win.Trojan.Agent",
    remote: "198.51.100.23",
    mail_from: "billing@invoices.example",
    from: "billing@invoices.example",
    recipients: ["sam@example.com"],
    subject: "Overdue invoice 88213",
    size: 184_320,
  },
];
route("GET /api/admin/quarantine", () => (requireAdmin(), { scanner: true, messages: quarantine }));
const removeQuarantined = (r: Req, action: string) => {
  requireAdmin();
  const m = quarantine.find((x) => x.id === id(r));
  if (!m) throw new HttpError(404, "not found");
  quarantine = quarantine.filter((x) => x !== m);
  audit(action, m.recipients.join(", "), m.virus);
  return { ok: true };
};
route("POST /api/admin/quarantine/{id}/release", (r) => removeQuarantined(r, "quarantine.release"));
route("DELETE /api/admin/quarantine/{id}", (r) => removeQuarantined(r, "quarantine.delete"));
route("GET /api/admin/audit", (r) => {
  requireAdmin();
  const q = (r.query.get("q") ?? "").toLowerCase();
  const before = Number(r.query.get("before")) || Infinity;
  const all = db.audit.filter(
    (e) => e.id < before && (!q || [e.actor, e.action, e.target, e.remote, e.detail].some((s) => s.toLowerCase().includes(q))),
  );
  const page: AuditPage = { entries: all.slice(0, 50), more: all.length > 50 };
  return page;
});

// --- Files ---

export interface File_ {
  blob: Blob;
  filename: string;
  download: boolean;
}

/**
 * The files of messages and calendars, which the web interface links to
 * instead of fetching them. Returns null for other URLs.
 */
export function file(url: URL): File_ | null {
  const download = url.searchParams.get("download") === "1";
  let m = /^\/api\/messages\/(\d+)\/raw$/.exec(url.pathname);
  if (m) {
    const msg = mail.getMessage(Number(m[1]));
    return { blob: new Blob([mail.rawMessage(msg)], { type: "text/plain;charset=utf-8" }), filename: `message-${msg.id}.eml`, download };
  }
  m = /^\/api\/messages\/(\d+)\/attachments\/([^/]+)$/.exec(url.pathname);
  if (m) {
    const msg = mail.getMessage(Number(m[1]));
    const part = decodeURIComponent(m[2]);
    const a = (msg.attachments ?? []).find((x) => x.part === part);
    const blob = msg.blobs[part];
    if (!a || !blob) throw new HttpError(404, "not found");
    return { blob: blob.type === a.content_type ? blob : new Blob([blob], { type: a.content_type }), filename: a.filename, download };
  }
  m = /^\/api\/calendars\/(\d+)\/export$/.exec(url.pathname);
  if (m) {
    const c = cal.getCalendar(Number(m[1]));
    return { blob: cal.exportCalendar(c.id), filename: `${c.name}.ics`, download: true };
  }
  return null;
}

function fileResponse(f: File_): Response {
  const disposition = f.download ? "attachment" : "inline";
  return new Response(f.blob, {
    headers: { "Content-Type": f.blob.type, "Content-Disposition": `${disposition}; filename*=UTF-8''${encodeURIComponent(f.filename)}` },
  });
}

// --- Dispatch ---

function json(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), { status, headers: { "Content-Type": "application/json" } });
}

/** Answers a request to /api like the server would. */
export async function handle(method: string, url: URL, body: BodyInit | null | undefined): Promise<Response> {
  try {
    const path = url.pathname;
    let allowed = false;
    for (const rt of routes) {
      const m = rt.pattern.exec(path);
      if (!m) continue;
      allowed = true;
      if (rt.method !== method.toUpperCase()) continue;
      const params: Record<string, string> = {};
      rt.keys.forEach((k, i) => (params[k] = m[i + 1]));
      const public_ = path === "/api/session" || path === "/api/login" || path === "/api/setup" || path.startsWith("/api/secure/");
      if (!db.signedIn && !public_) throw new HttpError(401, "not signed in");
      let parsed: unknown = {};
      let blob: Blob | null = null;
      if (body instanceof Blob) blob = body;
      else if (typeof body === "string" && body) {
        try {
          parsed = JSON.parse(body);
        } catch {
          throw new HttpError(400, "invalid JSON");
        }
      }
      const res = await rt.handler({ url, params, query: url.searchParams, body: parsed ?? {}, blob });
      return res instanceof Response ? res : json(res ?? {});
    }
    throw new HttpError(allowed ? 405 : 404, allowed ? "method not allowed" : "not found");
  } catch (err) {
    if (err instanceof HttpError) return json({ error: err.message }, err.status);
    console.error("demo API:", err);
    return json({ error: "internal error" }, 500);
  }
}
