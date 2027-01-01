// In-memory state of the demo, which runs the web interface without a
// server. Everything is lost when the page is reloaded.

import { browserZone } from "../calendarTime";
import type {
  Address,
  Alias,
  AuditEntry,
  AuthSummary,
  Calendar,
  CalendarShare,
  ChangeEvent,
  ComposeState,
  Contact,
  Domain,
  EventGuest,
  EventKind,
  Filter,
  Label,
  Mailbox,
  Message,
  OOFDecline,
  PartStatus,
  QueueEntry,
  SenderPref,
  Settings,
  SpecialUse,
  User,
} from "../types";

export const hostname = "mail.example.com";
export const version = "demo";

export interface StoredMessage extends Message {
  /** The body as HTML; plain-text messages are converted when they are added. */
  html: string;
  /** Attachment contents by part. */
  blobs: Record<string, Blob>;
  /** What the composer shows for drafts. */
  compose?: ComposeState;
  auth?: AuthSummary;
  unsubscribe?: string;
  /** The calendar event an invitation is about. */
  inviteEventId?: number;
  secure?: { expires_at: string; failed_attempts: number };
}

export interface StoredEvent {
  id: number;
  calendar_id: number;
  uid: string;
  kind: EventKind;
  title: string;
  description: string;
  location: string;
  /** Milliseconds since the epoch; all-day events start and end at midnight UTC. */
  start: number;
  end: number;
  all_day: boolean;
  time_zone: string;
  rrule: string;
  busy: boolean;
  status: "confirmed" | "tentative" | "cancelled";
  organizer: string;
  organizer_name: string;
  invited_as: string;
  my_status?: PartStatus;
  guests: EventGuest[];
  oof_decline: OOFDecline;
  oof_message: string;
  oof_reply: boolean;
  /** Start times of deleted instances of a recurring event. */
  exdates: number[];
  /** Instances starting at or after this time were deleted or split off. */
  cutoff?: number;
}

export interface StoredCalendar extends Calendar {
  shares: CalendarShare[];
}

export interface StoredUpload {
  id: string;
  blob: Blob;
  filename: string;
  content_type: string;
}

export interface StoredSession {
  id: string;
  created_at: string;
  last_seen_at: string;
  expires_at: string;
  ip: string;
  user_agent: string;
}

let nextId = 1000;
export const newId = () => ++nextId;

export const now = () => Date.now();
export const iso = (t: number) => new Date(t).toISOString().replace(/\.\d{3}Z$/, "Z");
export const zero = "0001-01-01T00:00:00Z";

export const db = {
  signedIn: true,
  user: {
    id: 1,
    domain_id: 1,
    email: "alex@example.com",
    display_name: "Alex Rivera",
    is_admin: true,
    disabled: false,
    quota_bytes: 5 * 1024 * 1024 * 1024,
    created_at: iso(now() - 400 * 86400_000),
    used_bytes: 0,
    two_factor: false,
  } as User,
  users: [] as User[],
  settings: {
    signature: "<div>Alex Rivera<br>Product lead, Example Inc.</div>",
    conversation_view: true,
    reading_pane: "right",
    theme: "system",
    density: "comfortable",
    page_size: 50,
    external_images: "ask",
    undo_send_seconds: 5,
    desktop_notifications: false,
    vacation: { enabled: false, subject: "", body: "", start: "", end: "", contacts_only: false },
    calendar: {
      time_zone: browserZone(),
      extra_zones: [],
      week_start: 1,
      default_duration: 30,
      default_view: "week",
      auto_add_invites: "all",
    },
  } as Settings,
  mailboxes: [] as Mailbox[],
  labels: [] as Label[],
  messages: [] as StoredMessage[],
  uploads: new Map<string, StoredUpload>(),
  queue: [] as QueueEntry[],
  contacts: [] as Contact[],
  filters: [] as Filter[],
  senders: [] as SenderPref[],
  sessions: [] as StoredSession[],
  domains: [] as Domain[],
  aliases: [] as Alias[],
  audit: [] as AuditEntry[],
  calendars: [] as StoredCalendar[],
  events: [] as StoredEvent[],
};

export function mailbox(special: SpecialUse): Mailbox {
  return db.mailboxes.find((m) => m.special_use === special)!;
}

export function isTrash(m: { mailbox_id: number }): boolean {
  const mb = db.mailboxes.find((x) => x.id === m.mailbox_id);
  return mb?.special_use === "trash" || mb?.special_use === "junk";
}

/** The user's own addresses, lowercase. */
export function myAddresses(): string[] {
  return [db.user.email, ...db.aliases.filter((a) => a.user_id === db.user.id).map((a) => a.address)].map((a) => a.toLowerCase());
}

export function isMine(addr: string): boolean {
  return myAddresses().includes(addr.toLowerCase());
}

export function myAddress(): Address {
  return { name: db.user.display_name, address: db.user.email };
}

// --- Live updates ---

type Listener = (type: string, data: string) => void;
const listeners = new Set<Listener>();

export function subscribe(fn: Listener): () => void {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export function publish(ev: Partial<ChangeEvent>) {
  const data = JSON.stringify({ mailboxes: false, messages: false, added: null, ...ev });
  // Like the server, after the request that caused the change has been answered.
  setTimeout(() => {
    for (const l of listeners) l("change", data);
  }, 0);
}

export function audit(action: string, target: string, detail = "", actor = db.user.email) {
  db.audit.unshift({
    id: newId(),
    created_at: iso(now()),
    actor,
    action,
    target,
    remote: "203.0.113.7",
    source: "web",
    detail,
  });
}
