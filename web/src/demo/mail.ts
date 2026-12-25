// Mail of the demo: listing, searching, actions and composing.

import type {
  ActionResult,
  Address,
  Attachment,
  AttachmentRef,
  ComposeState,
  Conversation,
  ListResult,
  ListView,
  Message,
  MessageAction,
  MessageView,
  Participant,
  QueueEntry,
  Rendered,
  SaveDraftResult,
  SendResult,
} from "../types";
import { escapeHTML, textToHTML } from "../util";
import { db, iso, isMine, isTrash, mailbox, myAddress, newId, now, publish, type StoredMessage } from "./db";
import { HttpError } from "./http";

export interface NewMessage {
  mailbox: number;
  from: Address;
  to?: Address[];
  cc?: Address[];
  bcc?: Address[];
  subject: string;
  html?: string;
  text?: string;
  at: number;
  seen?: boolean;
  flagged?: boolean;
  answered?: boolean;
  draft?: boolean;
  labels?: number[];
  thread?: number;
  inReplyTo?: StoredMessage;
  attachments?: { filename: string; content_type: string; blob: Blob }[];
}

export function addMessage(o: NewMessage): StoredMessage {
  const id = newId();
  const html = o.html ?? textToHTML(o.text ?? "");
  const attachments: Attachment[] = [];
  const blobs: Record<string, Blob> = {};
  (o.attachments ?? []).forEach((a, i) => {
    const part = String(i + 2);
    attachments.push({ part, filename: a.filename, content_type: a.content_type, size: a.blob.size, inline: false });
    blobs[part] = a.blob;
  });
  const m: StoredMessage = {
    id,
    mailbox_id: o.mailbox,
    thread_id: o.thread ?? o.inReplyTo?.thread_id ?? newId(),
    message_id: `<${id}.${Math.random().toString(36).slice(2, 10)}@${(o.from.address.split("@")[1] || "example.com").toLowerCase()}>`,
    in_reply_to: o.inReplyTo?.message_id ?? "",
    references: o.inReplyTo ? [...(o.inReplyTo.references ?? []), o.inReplyTo.message_id] : [],
    subject: o.subject,
    from: o.from,
    to: o.to ?? [],
    cc: o.cc ?? [],
    bcc: o.bcc ?? [],
    reply_to: [],
    date: iso(o.at),
    received_at: iso(o.at),
    size: html.length + 600 + attachments.reduce((n, a) => n + a.size, 0),
    snippet: snippetOf(html),
    has_attachments: attachments.length > 0,
    attachments,
    seen: o.seen ?? false,
    flagged: o.flagged ?? false,
    answered: o.answered ?? false,
    draft: o.draft ?? false,
    deleted: false,
    keywords: [],
    labels: o.labels ?? [],
    html,
    blobs,
  };
  db.messages.push(m);
  return m;
}

function snippetOf(html: string): string {
  // Keep words of separate paragraphs and lines apart.
  html = html.replace(/<\/(p|div|li|h\d|tr|td|th|blockquote)>|<br\s*\/?>/gi, "$& ");
  const doc = new DOMParser().parseFromString(html, "text/html");
  doc.querySelectorAll(".tm_quote, blockquote, style").forEach((e) => e.remove());
  return (doc.body.textContent ?? "").replace(/\s+/g, " ").trim().slice(0, 200);
}

function textOf(html: string): string {
  return new DOMParser().parseFromString(html, "text/html").body.textContent ?? "";
}

const baseCSS = `html,body{margin:0;padding:0;background:#fff;color:#202124}
body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Helvetica,Arial,sans-serif;font-size:14px;line-height:1.5;word-wrap:break-word;overflow-wrap:anywhere;padding:2px}
img{max-width:100%;height:auto}
table{max-width:100%}
pre{white-space:pre-wrap}
blockquote{margin:0 0 0 .8ex;border-left:2px solid #c6c9ce;padding-left:1ex;color:#5f6368}
a{color:#1a73e8}
.tm-quote{display:none}
body.tm-show-quotes .tm-quote{display:block}`;

/** Wraps a body like the server: a standalone document whose policy allows no scripts or remote content. */
export function render(html: string): Rendered {
  const doc = new DOMParser().parseFromString(html, "text/html");
  doc.querySelectorAll("script, iframe, object, embed, form, link, meta").forEach((e) => e.remove());
  const quotes = doc.querySelectorAll(".tm_quote, body > blockquote");
  quotes.forEach((q) => q.classList.add("tm-quote"));
  const csp = "default-src 'none'; img-src data:; style-src 'unsafe-inline'; font-src data:; form-action 'none'";
  return {
    document:
      `<!DOCTYPE html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${csp}">` +
      `<meta name="referrer" content="no-referrer"><base target="_blank"><style>${baseCSS}</style></head><body>` +
      doc.body.innerHTML +
      "</body></html>",
    remote_blocked: false,
    has_quote: quotes.length > 0,
  };
}

export function toMessage(m: StoredMessage): Message {
  const { html: _html, blobs: _blobs, compose: _compose, auth: _auth, unsubscribe: _unsub, inviteEventId: _inv, secure: _secure, ...rest } = m;
  return { ...rest, labels: [...(m.labels ?? [])] };
}

export function getMessage(id: number): StoredMessage {
  const m = db.messages.find((x) => x.id === id && !x.deleted);
  if (!m) throw new HttpError(404, "not found");
  return m;
}

// --- Mailboxes and labels ---

export function mailboxCounts() {
  return db.mailboxes.map((mb) => {
    const msgs = db.messages.filter((m) => m.mailbox_id === mb.id && !m.deleted);
    return { ...mb, total: msgs.length, unread: msgs.filter((m) => !m.seen).length, size: msgs.reduce((n, m) => n + m.size, 0) };
  });
}

export function labelCounts() {
  return db.labels.map((l) => {
    const msgs = db.messages.filter((m) => !m.deleted && !isTrash(m) && m.labels?.includes(l.id));
    return { ...l, total: msgs.length, unread: msgs.filter((m) => !m.seen).length };
  });
}

// --- Search ---

interface Search {
  test: (m: StoredMessage) => boolean;
  in?: string;
}

function tokens(q: string): string[] {
  return [...q.matchAll(/(\S+?:)?"([^"]*)"|\S+/g)].map((t) => (t[2] !== undefined ? (t[1] ?? "") + t[2] : t[0]));
}

const has = (hay: string, needle: string) => hay.toLowerCase().includes(needle.toLowerCase());
const addrText = (list: Address[] | null) => (list ?? []).map((a) => `${a.name} ${a.address}`).join(" ");

function parseSearch(q: string): Search {
  const tests: ((m: StoredMessage) => boolean)[] = [];
  let inRef: string | undefined;
  for (const tok of tokens(q)) {
    const i = tok.indexOf(":");
    const key = i > 0 ? tok.slice(0, i).toLowerCase() : "";
    const val = i > 0 ? tok.slice(i + 1) : tok;
    switch (key) {
      case "from":
        tests.push((m) => has(addrText([m.from]), val));
        break;
      case "to":
        tests.push((m) => has(addrText([...(m.to ?? []), ...(m.cc ?? []), ...(m.bcc ?? [])]), val));
        break;
      case "subject":
        tests.push((m) => has(m.subject, val));
        break;
      case "is":
        switch (val.toLowerCase()) {
          case "unread":
            tests.push((m) => !m.seen);
            break;
          case "read":
            tests.push((m) => m.seen);
            break;
          case "starred":
          case "flagged":
            tests.push((m) => m.flagged);
            break;
          case "unstarred":
            tests.push((m) => !m.flagged);
            break;
        }
        break;
      case "has":
        if (/^attachments?$/i.test(val)) tests.push((m) => m.has_attachments);
        break;
      case "in":
        inRef = val.toLowerCase();
        break;
      case "label": {
        const l = db.labels.find((x) => x.name.toLowerCase() === val.toLowerCase());
        tests.push((m) => !!l && !!m.labels?.includes(l.id));
        break;
      }
      default:
        tests.push((m) => has(`${m.subject} ${addrText([m.from])} ${addrText(m.to)} ${addrText(m.cc)} ${textOf(m.html)}`, tok));
    }
  }
  return { test: (m) => tests.every((t) => t(m)), in: inRef };
}

const mailboxAliases: Record<string, string> = {
  inbox: "inbox",
  sent: "sent",
  drafts: "drafts",
  draft: "drafts",
  archive: "archive",
  junk: "junk",
  spam: "junk",
  trash: "trash",
  bin: "trash",
};

function inScope(view: ListView, m: StoredMessage): boolean {
  switch (view.kind) {
    case "mailbox":
      return m.mailbox_id === view.mailbox_id;
    case "label":
      return !!m.labels?.includes(view.label_id ?? 0) && !isTrash(m);
    case "starred":
      return m.flagged && !isTrash(m);
    default:
      return !isTrash(m);
  }
}

function scope(view: ListView, q: string): { msgs: StoredMessage[]; withTrash: boolean } {
  const s = parseSearch(q);
  let base: (m: StoredMessage) => boolean;
  let withTrash = false;
  if (s.in === "anywhere") {
    base = () => true;
    withTrash = true;
  } else if (s.in) {
    const special = mailboxAliases[s.in];
    const mb = db.mailboxes.find((x) => (special ? x.special_use === special : x.name.toLowerCase() === s.in));
    base = (m) => !!mb && m.mailbox_id === mb.id;
    withTrash = mb?.special_use === "trash" || mb?.special_use === "junk";
  } else {
    if (view.kind === "mailbox" && !db.mailboxes.some((x) => x.id === view.mailbox_id)) throw new HttpError(404, "not found");
    base = (m) => inScope(view, m);
    withTrash = view.kind === "mailbox" && isTrash({ mailbox_id: view.mailbox_id ?? 0 });
  }
  return { msgs: db.messages.filter((m) => !m.deleted && base(m) && s.test(m)), withTrash };
}

const byTime = (a: StoredMessage, b: StoredMessage) => a.received_at.localeCompare(b.received_at) || a.id - b.id;

export function listConversations(p: URLSearchParams): ListResult {
  const kind = (p.get("view") || "all") as ListView["kind"];
  const view: ListView = { kind, mailbox_id: Number(p.get("mailbox")) || 0, label_id: Number(p.get("label")) || 0 };
  const threaded = p.has("threaded") ? p.get("threaded") === "1" : db.settings.conversation_view;
  let limit = Number(p.get("limit")) || db.settings.page_size;
  if (limit <= 0 || limit > 500) limit = 50;
  const offset = Math.max(0, Number(p.get("offset")) || 0);
  const { msgs, withTrash } = scope(view, p.get("q") ?? "");
  const key = (m: StoredMessage) => (threaded ? m.thread_id : m.id);
  const groups = new Map<number, StoredMessage[]>();
  for (const m of msgs) groups.set(key(m), [...(groups.get(key(m)) ?? []), m]);
  const latest = (list: StoredMessage[]) => list.reduce((a, b) => (byTime(a, b) >= 0 ? a : b));
  const keys = [...groups.keys()].sort((a, b) => byTime(latest(groups.get(b)!), latest(groups.get(a)!)) || b - a);
  const conversations = keys.slice(offset, offset + limit).map((k) => {
    const scoped = groups.get(k)!;
    const union = threaded
      ? db.messages.filter((m) => m.thread_id === k && !m.deleted && (withTrash || !isTrash(m)))
      : scoped;
    return buildConversation(scoped, union.length ? union : scoped);
  });
  return { conversations, total: keys.length, offset, limit };
}

function buildConversation(scoped: StoredMessage[], union: StoredMessage[]): Conversation {
  scoped = [...scoped].sort(byTime);
  union = [...union].sort(byTime);
  const last = scoped[scoped.length - 1];
  const participants: Participant[] = [];
  const labels = new Set<number>();
  const mailboxes = new Set<number>();
  const c: Conversation = {
    thread_id: last.thread_id,
    message_ids: scoped.map((m) => m.id),
    latest_id: last.id,
    subject: last.subject || union.find((m) => m.subject)?.subject || "",
    snippet: last.snippet,
    participants,
    to: last.to,
    count: union.length,
    unread: false,
    starred: false,
    has_attachments: false,
    has_draft: false,
    labels: [],
    mailboxes: [],
    date: last.received_at,
  };
  for (const m of union) {
    if (!m.seen) c.unread = true;
    if (m.flagged) c.starred = true;
    if (m.has_attachments) c.has_attachments = true;
    if (m.draft) c.has_draft = true;
    m.labels?.forEach((l) => labels.add(l));
    mailboxes.add(m.mailbox_id);
    if (m.draft) continue;
    const p = participants.find((x) => x.address.toLowerCase() === m.from.address.toLowerCase());
    if (p) {
      if (!m.seen) p.unread = true;
      if (!p.name) p.name = m.from.name;
    } else if (participants.length < 10) {
      participants.push({ name: m.from.name, address: m.from.address, unread: !m.seen });
    }
  }
  c.labels = [...labels].sort((a, b) => a - b);
  c.mailboxes = [...mailboxes].sort((a, b) => a - b);
  return c;
}

export function threadMessages(threadId: number, withTrash: boolean): StoredMessage[] {
  return db.messages.filter((m) => m.thread_id === threadId && !m.deleted && (withTrash || !isTrash(m))).sort(byTime);
}

export function messageView(m: StoredMessage, invite: MessageView["invite"]): MessageView {
  const mb = db.mailboxes.find((x) => x.id === m.mailbox_id);
  const pref = db.senders.find((s) => s.address.toLowerCase() === m.from.address.toLowerCase());
  return {
    ...toMessage(m),
    mailbox_special: mb?.special_use ?? "",
    body: render(m.html),
    remote_allowed: false,
    sender_pref: pref?.kind ?? "",
    unsubscribe: m.unsubscribe,
    auth: m.auth,
    invite,
    secure: m.secure,
  };
}

// --- Actions ---

export interface ActionRequest {
  ids?: number[];
  thread_ids?: number[];
  view?: ListView;
  action: MessageAction;
  mailbox_id?: number;
  label_id?: number;
}

export function messageActions(req: ActionRequest): ActionResult {
  if (!req.ids?.length) throw new HttpError(400, "no messages selected");
  return applyAction(req.ids, req);
}

export function threadActions(req: ActionRequest): ActionResult {
  if (!req.thread_ids?.length) throw new HttpError(400, "no conversations selected");
  const view: ListView = req.view?.kind ? req.view : { kind: "all" };
  const inTrash = view.kind === "mailbox" && isTrash({ mailbox_id: view.mailbox_id ?? 0 });
  let ids: number[] = [];
  for (const tid of req.thread_ids) {
    const scoped = db.messages.filter((m) => m.thread_id === tid && !m.deleted && inScope(view, m)).sort(byTime);
    switch (req.action) {
      case "read":
      case "unread":
      case "unstar":
      case "label":
      case "unlabel":
      case "trash":
        ids.push(...threadMessages(tid, inTrash).map((m) => m.id));
        break;
      case "star":
        if (scoped.length) ids.push(scoped[scoped.length - 1].id);
        break;
      default:
        ids.push(...scoped.map((m) => m.id));
    }
  }
  if ((req.action === "archive" || req.action === "inbox" || req.action === "notspam") && view.kind !== "mailbox") {
    const skip = [mailbox("sent").id, mailbox("drafts").id];
    ids = ids.filter((id) => !skip.includes(getMessage(id).mailbox_id));
  }
  if (!ids.length) return { affected: 0 };
  return applyAction(ids, req);
}

function applyAction(ids: number[], req: ActionRequest): ActionResult {
  const msgs = ids.map((id) => db.messages.find((m) => m.id === id && !m.deleted)).filter((m): m is StoredMessage => !!m);
  const each = (fn: (m: StoredMessage) => void): ActionResult => {
    msgs.forEach(fn);
    publish({ mailboxes: true, messages: true });
    return { affected: msgs.length };
  };
  const moveTo = (dst: number): ActionResult => {
    if (!db.mailboxes.some((x) => x.id === dst)) throw new HttpError(404, "not found");
    const undo: { mailbox_id: number; ids: number[] }[] = [];
    let affected = 0;
    for (const m of msgs) {
      if (m.mailbox_id === dst) continue;
      let u = undo.find((x) => x.mailbox_id === m.mailbox_id);
      if (!u) undo.push((u = { mailbox_id: m.mailbox_id, ids: [] }));
      u.ids.push(m.id);
      m.mailbox_id = dst;
      affected++;
    }
    publish({ mailboxes: true, messages: true });
    return { affected, undo };
  };
  switch (req.action) {
    case "read":
      return each((m) => (m.seen = true));
    case "unread":
      return each((m) => (m.seen = false));
    case "star":
      return each((m) => (m.flagged = true));
    case "unstar":
      return each((m) => (m.flagged = false));
    case "archive":
      return moveTo(mailbox("archive").id);
    case "trash":
      return moveTo(mailbox("trash").id);
    case "spam":
      return moveTo(mailbox("junk").id);
    case "notspam":
    case "inbox":
      return moveTo(mailbox("inbox").id);
    case "move":
      if (!req.mailbox_id || req.mailbox_id <= 0) throw new HttpError(400, "choose a folder");
      return moveTo(req.mailbox_id);
    case "delete":
      return each((m) => (m.deleted = true));
    case "label":
    case "unlabel": {
      const id = req.label_id ?? 0;
      if (id <= 0) throw new HttpError(400, "choose a label");
      return each((m) => {
        const set = new Set(m.labels ?? []);
        if (req.action === "label") set.add(id);
        else set.delete(id);
        m.labels = [...set];
      });
    }
  }
  throw new HttpError(400, `unknown action "${req.action}"`);
}

// --- Composing ---

function formatQuoteDate(t: string): string {
  const d = new Date(t);
  const day = d.toLocaleDateString("en-US", { weekday: "short", month: "short", day: "numeric", year: "numeric" });
  return `${day} at ${d.toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" })}`;
}

function addressHTML(list: Address[]): string {
  return list.map((a) => (a.name ? `${escapeHTML(a.name)} &lt;${escapeHTML(a.address)}&gt;` : escapeHTML(a.address))).join(", ");
}

function prefixSubject(prefix: string, subject: string): string {
  return subject.toLowerCase().startsWith(prefix.toLowerCase()) ? subject : `${prefix} ${subject}`;
}

export function composeFrom(id: number, mode: string): ComposeState {
  const m = getMessage(id);
  const fromMe = isMine(m.from.address);
  const cs: ComposeState = { from: db.user.email, to: [], cc: [], bcc: [], subject: "", html: "", attachments: [] };
  if (fromMe) cs.from = m.from.address;
  else {
    const own = [...(m.to ?? []), ...(m.cc ?? []), ...(m.bcc ?? [])].find((a) => isMine(a.address));
    if (own) cs.from = own.address;
  }
  const from = addressHTML([m.from]);
  if (mode === "reply" || mode === "reply_all") {
    cs.in_reply_to_id = m.id;
    cs.subject = prefixSubject("Re:", m.subject);
    const seen = new Set<string>();
    const add = (dst: Address[], list: Address[] | null, skipOwn: boolean) => {
      for (const a of list ?? []) {
        const k = a.address.toLowerCase();
        if (!a.address || seen.has(k) || (skipOwn && isMine(a.address))) continue;
        seen.add(k);
        dst.push(a);
      }
    };
    add(cs.to, fromMe ? m.to : m.reply_to?.length ? m.reply_to : [m.from], false);
    if (mode === "reply_all") {
      if (!fromMe) add(cs.to, m.to, true);
      add(cs.cc, m.cc, true);
    }
    cs.html =
      `<div class="tm_quote"><div>On ${escapeHTML(formatQuoteDate(m.date))}, ${from} wrote:</div>` +
      `<blockquote type="cite" style="margin:0 0 0 .8ex;border-left:1px solid #ccc;padding-left:1ex">${m.html}</blockquote></div>`;
  } else if (mode === "forward") {
    cs.forward_of_id = m.id;
    cs.subject = prefixSubject("Fwd:", m.subject);
    let hdr = `---------- Forwarded message ---------<br>From: ${from}<br>Date: ${escapeHTML(formatQuoteDate(m.date))}<br>Subject: ${escapeHTML(m.subject)}<br>`;
    if (m.to?.length) hdr += `To: ${addressHTML(m.to)}<br>`;
    if (m.cc?.length) hdr += `Cc: ${addressHTML(m.cc)}<br>`;
    cs.html = `<div class="tm_quote"><div>${hdr}</div><br>${m.html}</div>`;
    cs.attachments = (m.attachments ?? []).map((a) => ({
      message_id: m.id,
      part: a.part,
      filename: a.filename,
      content_type: a.content_type,
      size: a.size,
    }));
  } else {
    throw new HttpError(400, "unknown mode");
  }
  return cs;
}

function resolveAttachments(refs: AttachmentRef[]): { filename: string; content_type: string; blob: Blob }[] {
  return refs.flatMap((r) => {
    const blob = r.upload_id ? db.uploads.get(r.upload_id)?.blob : r.message_id && r.part ? db.messages.find((m) => m.id === r.message_id)?.blobs[r.part] : undefined;
    return blob ? [{ filename: r.filename, content_type: r.content_type, blob }] : [];
  });
}

function sender(cs: ComposeState): Address {
  const addr = isMine(cs.from) ? cs.from : db.user.email;
  return { name: db.user.display_name, address: addr };
}

function threadFor(cs: ComposeState): number | undefined {
  const ref = cs.in_reply_to_id || cs.forward_of_id;
  return ref ? db.messages.find((m) => m.id === ref)?.thread_id : undefined;
}

export function getDraft(id: number): ComposeState {
  const m = getMessage(id);
  if (!m.draft) throw new HttpError(404, "not found");
  return { ...(m.compose ?? { from: m.from.address, to: m.to ?? [], cc: m.cc ?? [], bcc: m.bcc ?? [], subject: m.subject, html: m.html, attachments: [] }), draft_id: m.id };
}

export function saveDraft(cs: ComposeState): SaveDraftResult {
  const old = cs.draft_id ? db.messages.find((m) => m.id === cs.draft_id && m.draft && !m.deleted) : undefined;
  const replyTo = cs.in_reply_to_id ? db.messages.find((m) => m.id === cs.in_reply_to_id) : undefined;
  const fresh = addMessage({
    mailbox: mailbox("drafts").id,
    from: sender(cs),
    to: cs.to,
    cc: cs.cc,
    bcc: cs.bcc,
    subject: cs.subject,
    html: cs.html,
    at: now(),
    seen: true,
    draft: true,
    thread: old?.thread_id ?? threadFor(cs),
    inReplyTo: replyTo,
    attachments: resolveAttachments(cs.attachments ?? []),
  });
  let m = fresh;
  if (old) {
    // Keep the draft's ID, as the composer and an open conversation refer to it.
    db.messages.splice(db.messages.indexOf(fresh), 1);
    Object.assign(old, { ...fresh, id: old.id, thread_id: old.thread_id, message_id: old.message_id, labels: old.labels });
    m = old;
  }
  m.compose = { ...cs, draft_id: undefined };
  const attachments: AttachmentRef[] = (m.attachments ?? []).map((a) => ({
    message_id: m.id,
    part: a.part,
    filename: a.filename,
    content_type: a.content_type,
    size: a.size,
  }));
  m.compose.attachments = attachments;
  publish({ mailboxes: true, messages: true });
  return { draft_id: m.id, thread_id: m.thread_id, attachments };
}

const timers = new Map<number, number>();

export function send(cs: ComposeState): SendResult {
  const rcpts = [...(cs.to ?? []), ...(cs.cc ?? []), ...(cs.bcc ?? [])];
  if (!rcpts.length) throw new HttpError(400, "add at least one recipient");
  let delay = db.settings.undo_send_seconds * 1000;
  let scheduled = false;
  if (cs.schedule_at) {
    const d = Date.parse(cs.schedule_at) - now();
    if (d > 366 * 86400_000) throw new HttpError(400, "messages can be scheduled at most a year ahead");
    if (d > 0) {
      scheduled = true;
      delay = Math.max(delay, d);
    }
  }
  const draft = cs.draft_id ? db.messages.find((m) => m.id === cs.draft_id && m.draft && !m.deleted) : undefined;
  const replyTo = cs.in_reply_to_id ? db.messages.find((m) => m.id === cs.in_reply_to_id) : undefined;
  const sent = addMessage({
    mailbox: mailbox("sent").id,
    from: sender(cs),
    to: cs.to,
    cc: cs.cc,
    bcc: cs.bcc,
    subject: cs.subject,
    html: cs.html,
    at: now(),
    seen: true,
    thread: draft?.thread_id ?? threadFor(cs),
    inReplyTo: replyTo,
    attachments: resolveAttachments(cs.attachments ?? []),
  });
  const sentAttachments: AttachmentRef[] = (sent.attachments ?? []).map((a) => ({
    message_id: sent.id,
    part: a.part,
    filename: a.filename,
    content_type: a.content_type,
    size: a.size,
  }));
  sent.compose = { ...cs, draft_id: undefined, schedule_at: undefined, secure: undefined, secure_draft: !!cs.secure, attachments: sentAttachments };
  if (cs.secure) sent.secure = { expires_at: iso(now() + (cs.secure.expires_days || 7) * 86400_000), failed_attempts: 0 };
  if (draft) draft.deleted = true;
  if (replyTo) replyTo.answered = true;
  for (const r of cs.attachments ?? []) if (r.upload_id) db.uploads.delete(r.upload_id);
  const sendAt = now() + delay;
  const entry: QueueEntry = {
    id: newId(),
    user_id: db.user.id,
    mail_from: sent.from.address,
    message_id: sent.message_id,
    subject: sent.subject,
    sent_copy_id: sent.id,
    scheduled,
    size: sent.size,
    created_at: iso(now()),
    recipients: rcpts.map((a) => ({
      id: newId(),
      rcpt: a.address,
      domain: a.address.split("@")[1] ?? "",
      status: "pending",
      attempts: 0,
      next_attempt_at: iso(sendAt),
      last_attempt_at: "0001-01-01T00:00:00Z",
      last_error: "",
    })),
  };
  db.queue.push(entry);
  scheduleDelivery(entry, sent, sendAt);
  publish({ mailboxes: true, messages: true });
  return { queue_id: entry.id, send_at: iso(sendAt), scheduled, message_id: sent.id, thread_id: sent.thread_id };
}

const MAX_TIMER_DELAY = 2_147_483_647;

function scheduleDelivery(entry: QueueEntry, sent: StoredMessage, sendAt: number) {
  if (!db.queue.some((e) => e.id === entry.id)) return;
  const remaining = sendAt - now();
  if (remaining <= 0) {
    deliver(entry, sent);
    return;
  }
  window.clearTimeout(timers.get(entry.id));
  timers.set(entry.id, window.setTimeout(() => scheduleDelivery(entry, sent, sendAt), Math.min(remaining, MAX_TIMER_DELAY)));
}

/** "Delivers" a message: it leaves the queue, and colleagues of the demo reply a little later. */
function deliver(entry: QueueEntry, sent: StoredMessage) {
  timers.delete(entry.id);
  if (!db.queue.some((e) => e.id === entry.id)) return;
  db.queue = db.queue.filter((e) => e.id !== entry.id);
  publish({ messages: true });
  const colleague = (sent.to ?? []).find((a) => autoRepliers.includes(a.address.toLowerCase()));
  if (!colleague) return;
  window.setTimeout(() => {
    if (sent.deleted) return;
    const name = db.contacts.find((c) => c.email === colleague.address.toLowerCase())?.name ?? colleague.name;
    const reply = addMessage({
      mailbox: mailbox("inbox").id,
      from: { name, address: colleague.address.toLowerCase() },
      to: [myAddress()],
      subject: prefixSubject("Re:", sent.subject),
      html:
        `<p>Thanks, ${escapeHTML(db.user.display_name.split(" ")[0])}! Got it.</p><p>${escapeHTML(name.split(" ")[0])}</p>` +
        `<p style="color:#5f6368;font-size:12px">This reply was made up by the TitoMail demo; nothing was sent.</p>`,
      at: now(),
      inReplyTo: sent,
    });
    publish({ mailboxes: true, messages: true, added: [reply.mailbox_id] });
  }, 4000);
}

export const autoRepliers = ["sam@example.com", "priya@example.com"];

export function cancelSend(queueId: number): { draft_id: number; secure?: boolean } {
  const e = db.queue.find((x) => x.id === queueId && x.user_id === db.user.id);
  if (!e) throw new HttpError(404, "not found");
  window.clearTimeout(timers.get(e.id));
  timers.delete(e.id);
  db.queue = db.queue.filter((x) => x.id !== e.id);
  const sent = db.messages.find((m) => m.id === e.sent_copy_id);
  if (!sent) throw new HttpError(404, "not found");
  sent.mailbox_id = mailbox("drafts").id;
  sent.draft = true;
  sent.secure = undefined;
  publish({ mailboxes: true, messages: true });
  return { draft_id: sent.id, secure: sent.compose?.secure_draft || undefined };
}

/** A made-up source of a message for "Show original". */
export function rawMessage(m: StoredMessage): string {
  const addrs = (list: Address[] | null) => (list ?? []).map((a) => (a.name ? `"${a.name}" <${a.address}>` : a.address)).join(", ");
  const lines = [
    `Message-ID: ${m.message_id}`,
    `Date: ${new Date(m.date).toUTCString()}`,
    `From: ${addrs([m.from])}`,
    `To: ${addrs(m.to)}`,
  ];
  if (m.cc?.length) lines.push(`Cc: ${addrs(m.cc)}`);
  if (m.in_reply_to) lines.push(`In-Reply-To: ${m.in_reply_to}`);
  lines.push(`Subject: ${m.subject}`, "MIME-Version: 1.0", "Content-Type: text/html; charset=utf-8", "", m.html);
  return lines.join("\r\n");
}
