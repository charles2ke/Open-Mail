import type {
  Quarantine,
  SpamFilter,
  SpamSettings,
  AppPassword,
  TwoFactor,
  TwoFactorSetup,
  ActionResult,
  Address,
  Alias,
  AttachmentRef,
  AuditPage,
  Calendar,
  CalendarEvent,
  CalendarShare,
  CalendarSharing,
  ComposeState,
  Contact,
  DNSRecord,
  Domain,
  EventInput,
  EventList,
  EventScope,
  Filter,
  HolidayRegion,
  ImportResult,
  Invite,
  Label,
  ListResult,
  ListView,
  Mailbox,
  MessageAction,
  MessageView,
  Overview,
  PartStatus,
  QueueEntry,
  SaveDraftResult,
  SecureInfo,
  SecureMessage,
  SenderPref,
  SendResult,
  SessionInfo,
  Settings,
  Thread,
  Upload,
  User,
  WebSession,
} from "./types";

export class ApiError extends Error {
  status: number;
  /** Signing in needs a two-factor code besides the password. */
  twoFactorRequired: boolean;
  constructor(status: number, message: string, twoFactorRequired = false) {
    super(message);
    this.status = status;
    this.twoFactorRequired = twoFactorRequired;
  }
}

let csrfToken = "";
let unauthorizedHandler: (() => void) | null = null;

export function setCSRFToken(token: string) {
  csrfToken = token;
}

/** Registers a callback for when the session has expired. */
export function onUnauthorized(fn: () => void) {
  unauthorizedHandler = fn;
}

async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  const headers: Record<string, string> = {};
  let payload: BodyInit | undefined;
  if (body instanceof FormData) {
    payload = body;
  } else if (body instanceof Blob) {
    // Files are sent as they are, such as an iCalendar file to import.
    headers["Content-Type"] = body.type || "application/octet-stream";
    payload = body;
  } else if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    payload = JSON.stringify(body);
  }
  if (method !== "GET" && csrfToken) headers["X-CSRF-Token"] = csrfToken;
  let res: Response;
  try {
    res = await fetch(path, { method, headers, body: payload, credentials: "same-origin", signal });
  } catch (err) {
    if (err instanceof DOMException && err.name === "AbortError") throw err;
    throw new ApiError(0, "Can't reach the server. Check your connection and try again.");
  }
  const text = await res.text();
  let data: unknown;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = undefined;
    }
  }
  if (!res.ok) {
    const fail = data as { error?: string; two_factor_required?: boolean } | undefined;
    const msg = fail?.error || `${res.status} ${res.statusText}`;
    if (res.status === 401 && path !== "/api/login" && unauthorizedHandler) unauthorizedHandler();
    throw new ApiError(res.status, msg, fail?.two_factor_required);
  }
  return data as T;
}

const get = <T>(path: string, signal?: AbortSignal) => request<T>("GET", path, undefined, signal);
const post = <T>(path: string, body?: unknown) => request<T>("POST", path, body ?? {});
const put = <T>(path: string, body: unknown) => request<T>("PUT", path, body);
const patch = <T>(path: string, body: unknown) => request<T>("PATCH", path, body);
const del = <T>(path: string) => request<T>("DELETE", path);

export interface ActionBody {
  action: MessageAction;
  mailbox_id?: number;
  label_id?: number;
}

export const api = {
  session: () => get<SessionInfo>("/api/session"),
  login: (email: string, password: string, code = "") => post<SessionInfo>("/api/login", { email, password, code }),
  setup: (body: { token: string; email: string; password: string; display_name: string }) =>
    post<SessionInfo>("/api/setup", body),
  logout: () => post<unknown>("/api/logout"),

  mailboxes: () => get<Mailbox[]>("/api/mailboxes"),
  createMailbox: (name: string) => post<Mailbox>("/api/mailboxes", { name }),
  updateMailbox: (id: number, body: { name?: string; subscribed?: boolean }) => patch<Mailbox>(`/api/mailboxes/${id}`, body),
  deleteMailbox: (id: number) => del<unknown>(`/api/mailboxes/${id}`),
  emptyMailbox: (id: number) => post<{ deleted: number }>(`/api/mailboxes/${id}/empty`),

  labels: () => get<Label[]>("/api/labels"),
  createLabel: (name: string, color: string) => post<Label>("/api/labels", { name, color }),
  updateLabel: (id: number, body: { name?: string; color?: string }) => patch<Label>(`/api/labels/${id}`, body),
  deleteLabel: (id: number) => del<unknown>(`/api/labels/${id}`),

  conversations: (params: URLSearchParams, signal?: AbortSignal) => get<ListResult>(`/api/conversations?${params}`, signal),
  thread: (id: number, trash: boolean) => get<Thread>(`/api/threads/${id}${trash ? "?trash=1" : ""}`),
  message: (id: number, remote: boolean) => get<MessageView>(`/api/messages/${id}${remote ? "?remote=1" : ""}`),
  composeFrom: (id: number, mode: "reply" | "reply_all" | "forward") =>
    get<ComposeState>(`/api/messages/${id}/compose?mode=${mode}`),
  messageAction: (ids: number[], body: ActionBody) => post<ActionResult>("/api/messages/actions", { ids, ...body }),
  threadAction: (threadIds: number[], view: ListView, body: ActionBody) =>
    post<ActionResult>("/api/threads/actions", { thread_ids: threadIds, view, ...body }),

  draft: (id: number) => get<ComposeState>(`/api/drafts/${id}`),
  saveDraft: (state: ComposeState) => post<SaveDraftResult>("/api/drafts", state),
  send: (state: ComposeState) => post<SendResult>("/api/send", state),
  outbox: () => get<QueueEntry[]>("/api/outbox"),
  revokeSecure: (messageId: number) => post<unknown>(`/api/messages/${messageId}/secure/revoke`),
  secureInfo: (token: string) => get<SecureInfo>(`/api/secure/${encodeURIComponent(token)}`),
  openSecure: (token: string, password: string) =>
    post<SecureMessage>(`/api/secure/${encodeURIComponent(token)}/open`, { password }),
  cancelSend: (queueId: number) => post<{ draft_id: number; secure?: boolean }>(`/api/outbox/${queueId}/cancel`),

  contacts: (q = "", saved = false) =>
    get<Contact[]>(`/api/contacts?${new URLSearchParams({ q, ...(saved ? { saved: "1" } : {}) })}`),
  saveContact: (c: Partial<Contact>) =>
    c.id ? put<Contact>(`/api/contacts/${c.id}`, c) : post<Contact>("/api/contacts", c),
  deleteContact: (id: number) => del<unknown>(`/api/contacts/${id}`),
  autocomplete: (q: string, signal?: AbortSignal) =>
    get<Address[]>(`/api/autocomplete?q=${encodeURIComponent(q)}`, signal),

  settings: () => get<Settings>("/api/settings"),
  saveSettings: (s: Settings) => put<Settings>("/api/settings", s),
  updateAccount: (displayName: string) => patch<User>("/api/account", { display_name: displayName }),
  changePassword: (current: string, next: string) => post<unknown>("/api/account/password", { current, new: next }),
  twoFactor: () => get<TwoFactor>("/api/account/2fa"),
  setupTwoFactor: (password: string) => post<TwoFactorSetup>("/api/account/2fa/setup", { password }),
  enableTwoFactor: (code: string) => post<{ recovery_codes: string[] }>("/api/account/2fa/enable", { code }),
  disableTwoFactor: (password: string, code: string) => post<unknown>("/api/account/2fa/disable", { password, code }),
  newRecoveryCodes: (password: string, code: string) =>
    post<{ recovery_codes: string[] }>("/api/account/2fa/recovery-codes", { password, code }),
  appPasswords: () => get<AppPassword[]>("/api/account/app-passwords"),
  createAppPassword: (name: string, password: string) =>
    post<{ app_password: AppPassword; secret: string }>("/api/account/app-passwords", { name, password }),
  revokeAppPassword: (id: number) => del<unknown>(`/api/account/app-passwords/${id}`),
  sessions: () => get<WebSession[]>("/api/account/sessions"),
  revokeSession: (id: string) => del<unknown>(`/api/account/sessions/${encodeURIComponent(id)}`),
  revokeOtherSessions: () => del<{ ended: number }>("/api/account/sessions"),
  myAliases: () => get<Alias[]>("/api/account/aliases"),

  filters: () => get<Filter[]>("/api/filters"),
  saveFilter: (f: Filter) => (f.id ? put<Filter>(`/api/filters/${f.id}`, f) : post<Filter>("/api/filters", f)),
  deleteFilter: (id: number) => del<unknown>(`/api/filters/${id}`),

  spamFilter: () => get<SpamFilter>("/api/spam"),
  trainSpamFilter: () => post<SpamFilter>("/api/spam/train"),
  resetSpamFilter: () => del<SpamFilter>("/api/spam"),

  senders: () => get<SenderPref[]>("/api/senders"),
  setSender: (address: string, kind: "trusted" | "blocked") => post<unknown>("/api/senders", { address, kind }),
  deleteSender: (address: string) => del<unknown>(`/api/senders?address=${encodeURIComponent(address)}`),

  calendars: () => get<Calendar[]>("/api/calendars"),
  createCalendar: (body: { name?: string; color?: string; description?: string; holiday_region?: string }) =>
    post<Calendar>("/api/calendars", body),
  updateCalendar: (id: number, body: { name?: string; color?: string; description?: string }) =>
    patch<Calendar>(`/api/calendars/${id}`, body),
  deleteCalendar: (id: number) => del<unknown>(`/api/calendars/${id}`),
  calendarSharing: (id: number) => get<CalendarSharing>(`/api/calendars/${id}/sharing`),
  shareCalendar: (id: number, email: string, role: CalendarShare["role"]) =>
    put<CalendarSharing>(`/api/calendars/${id}/shares`, { email, role }),
  unshareCalendar: (id: number, email: string) => del<CalendarSharing>(`/api/calendars/${id}/shares/${encodeURIComponent(email)}`),
  setCalendarFeed: (id: number, enabled: boolean) => post<CalendarSharing>(`/api/calendars/${id}/feed`, { enabled }),
  importCalendar: (id: number, file: Blob) => request<ImportResult>("POST", `/api/calendars/${id}/import`, file),
  holidayRegions: () => get<HolidayRegion[]>("/api/holidays/regions"),

  events: (from: string, to: string, calendars?: number[], signal?: AbortSignal) => {
    const params = new URLSearchParams({ from, to });
    if (calendars) params.set("calendars", calendars.join(","));
    return get<EventList>(`/api/calendar/events?${params}`, signal);
  },
  event: (id: number, instance?: string) =>
    get<CalendarEvent>(`/api/calendar/events/${id}${instance ? `?instance=${encodeURIComponent(instance)}` : ""}`),
  createEvent: (body: EventInput) => post<CalendarEvent>("/api/calendar/events", body),
  updateEvent: (id: number, body: EventInput, scope: EventScope = "all", instance?: string) =>
    put<CalendarEvent>(`/api/calendar/events/${id}?${scopeParams(scope, instance)}`, body),
  deleteEvent: (id: number, scope: EventScope = "all", instance?: string, notify = true) =>
    del<unknown>(`/api/calendar/events/${id}?${scopeParams(scope, instance, notify)}`),
  rsvp: (id: number, status: PartStatus, opts: { instance?: string; scope?: "this" | "all"; comment?: string } = {}) =>
    post<CalendarEvent>(`/api/calendar/events/${id}/rsvp?${scopeParams(opts.scope ?? "all", opts.instance)}`, {
      status,
      comment: opts.comment ?? "",
    }),
  answerInvite: (messageId: number, status?: PartStatus, comment = "") =>
    post<Invite>(`/api/messages/${messageId}/invite`, { status: status ?? "", comment }),

  admin: {
    overview: () => get<Overview>("/api/admin/overview"),
    domains: () => get<Domain[]>("/api/admin/domains"),
    createDomain: (name: string) => post<Domain>("/api/admin/domains", { name }),
    deleteDomain: (id: number) => del<unknown>(`/api/admin/domains/${id}`),
    dns: (id: number, check: boolean) =>
      get<{ domain: Domain; hostname: string; records: DNSRecord[] }>(`/api/admin/domains/${id}/dns${check ? "?check=1" : ""}`),
    users: () => get<User[]>("/api/admin/users"),
    createUser: (body: { email: string; password: string; display_name: string; is_admin: boolean; quota_bytes: number }) =>
      post<User>("/api/admin/users", body),
    updateUser: (
      id: number,
      body: { display_name?: string; is_admin?: boolean; disabled?: boolean; quota_bytes?: number; password?: string },
    ) => patch<User>(`/api/admin/users/${id}`, body),
    deleteUser: (id: number) => del<unknown>(`/api/admin/users/${id}`),
    signOutUser: (id: number) => post<{ ended: number }>(`/api/admin/users/${id}/signout`),
    resetTwoFactor: (id: number) => del<unknown>(`/api/admin/users/${id}/2fa`),
    aliases: () => get<Alias[]>("/api/admin/aliases"),
    createAlias: (address: string, userId: number) => post<Alias>("/api/admin/aliases", { address, user_id: userId }),
    deleteAlias: (id: number) => del<unknown>(`/api/admin/aliases/${id}`),
    queue: () => get<QueueEntry[]>("/api/admin/queue"),
    retryQueue: (id: number) => post<unknown>(`/api/admin/queue/${id}/retry`),
    deleteQueue: (id: number) => del<unknown>(`/api/admin/queue/${id}`),
    spam: () => get<SpamSettings>("/api/admin/spam"),
    setSpam: (body: SpamSettings) => put<SpamSettings>("/api/admin/spam", body),
    quarantine: () => get<Quarantine>("/api/admin/quarantine"),
    releaseQuarantined: (id: number) => post<unknown>(`/api/admin/quarantine/${id}/release`),
    deleteQuarantined: (id: number) => del<unknown>(`/api/admin/quarantine/${id}`),
    audit: (q: string, before?: number) =>
      get<AuditPage>(`/api/admin/audit?${new URLSearchParams({ q, ...(before ? { before: String(before) } : {}) })}`),
  },
};

/**
 * Uploads a file for use as an attachment, reporting progress (0..1).
 * fetch() cannot report upload progress, so this uses XMLHttpRequest.
 */
export function uploadFile(file: File, onProgress: (p: number) => void, signal?: AbortSignal): Promise<Upload> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", "/api/uploads");
    if (csrfToken) xhr.setRequestHeader("X-CSRF-Token", csrfToken);
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) onProgress(e.loaded / e.total);
    };
    xhr.onload = () => {
      let data: unknown;
      try {
        data = JSON.parse(xhr.responseText);
      } catch {
        data = undefined;
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(data as Upload);
      } else {
        if (xhr.status === 401 && unauthorizedHandler) unauthorizedHandler();
        const msg = (data as { error?: string } | undefined)?.error;
        reject(new ApiError(xhr.status, msg || (xhr.status === 413 ? "The file is too large" : `Upload failed (${xhr.status})`)));
      }
    };
    xhr.onerror = () => reject(new ApiError(0, "Upload failed: the server could not be reached"));
    xhr.onabort = () => reject(new DOMException("Upload cancelled", "AbortError"));
    signal?.addEventListener("abort", () => xhr.abort());
    const form = new FormData();
    form.append("file", file, file.name);
    xhr.send(form);
  });
}

function scopeParams(scope: EventScope, instance?: string, notify = true): URLSearchParams {
  const p = new URLSearchParams({ scope });
  if (instance) p.set("instance", instance);
  if (!notify) p.set("notify", "0");
  return p;
}

export function calendarExportURL(id: number) {
  return `/api/calendars/${id}/export`;
}

export function attachmentURL(messageId: number, part: string, download = false) {
  return `/api/messages/${messageId}/attachments/${encodeURIComponent(part)}${download ? "?download=1" : ""}`;
}

export function refURL(ref: AttachmentRef): string | null {
  return ref.message_id && ref.part ? attachmentURL(ref.message_id, ref.part) : null;
}

export function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err);
}
