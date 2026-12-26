// Calendars and events of the demo.

import { addDays, buildRule, dayMillis, daysInMonth, diffDays, formatWhen, fromWall, isValidZone, lastOfMonth, parseRule, ruleDays, startOfWeek, utcDay, wallTime, weekday, type RepeatRule } from "../calendarTime";
import { describeRule } from "../components/EventEditor";
import type { Calendar, CalendarEvent, CalendarSharing, EventInput, EventScope, HolidayRegion, ImportResult, Invite, PartStatus } from "../types";
import { db, iso, isMine, newId, now, publish, type StoredCalendar, type StoredEvent, type StoredMessage } from "./db";
import { HttpError } from "./http";
import { autoRepliers } from "./mail";

export const holidayRegions: (HolidayRegion & { days: [string, string][] })[] = [
  { code: "DE", name: "Germany", days: [["01-01", "Neujahr"], ["05-01", "Tag der Arbeit"], ["10-03", "Tag der Deutschen Einheit"], ["12-25", "1. Weihnachtstag"], ["12-26", "2. Weihnachtstag"]] },
  { code: "FR", name: "France", days: [["01-01", "Jour de l'an"], ["05-01", "Fête du Travail"], ["07-14", "Fête nationale"], ["11-11", "Armistice"], ["12-25", "Noël"]] },
  { code: "KE", name: "Kenya", days: [["01-01", "New Year's Day"], ["05-01", "Labour Day"], ["06-01", "Madaraka Day"], ["10-20", "Mashujaa Day"], ["12-12", "Jamhuri Day"], ["12-25", "Christmas Day"], ["12-26", "Boxing Day"]] },
  { code: "GB", name: "United Kingdom", days: [["01-01", "New Year's Day"], ["12-25", "Christmas Day"], ["12-26", "Boxing Day"]] },
  { code: "US", name: "United States", days: [["01-01", "New Year's Day"], ["06-19", "Juneteenth"], ["07-04", "Independence Day"], ["11-11", "Veterans Day"], ["12-25", "Christmas Day"]] },
];

// --- Calendars ---

export function calendarView(c: StoredCalendar): Calendar {
  const { shares: _shares, ...rest } = c;
  return { ...rest, has_feed: c.has_feed };
}

export function getCalendar(id: number): StoredCalendar {
  const c = db.calendars.find((x) => x.id === id);
  if (!c) throw new HttpError(404, "not found");
  return c;
}

export function createCalendar(body: { name?: string; color?: string; description?: string; holiday_region?: string }): Calendar {
  let name = (body.name ?? "").trim();
  const region = holidayRegions.find((r) => r.code === body.holiday_region);
  if (body.holiday_region) {
    if (!region) throw new HttpError(400, "unknown holiday region");
    if (db.calendars.some((c) => c.holiday_region === region.code)) throw new HttpError(409, "you already have this holiday calendar");
    name = `Holidays in ${region.name}`;
  }
  if (!name) throw new HttpError(400, "the calendar needs a name");
  const c: StoredCalendar = {
    id: newId(),
    owner_email: db.user.email,
    owner_name: db.user.display_name,
    name,
    color: body.color || (region ? "#0b8043" : "#039be5"),
    description: body.description ?? "",
    is_default: false,
    holiday_region: region?.code ?? "",
    role: "owner",
    created_at: iso(now()),
    can_edit: !region,
    has_feed: false,
    shares: [],
  };
  db.calendars.push(c);
  publish({ calendar: true });
  return calendarView(c);
}

export function updateCalendar(id: number, body: { name?: string; color?: string; description?: string }): Calendar {
  const c = getCalendar(id);
  if (body.color) c.color = body.color;
  if (c.role === "owner" && !c.holiday_region) {
    if (body.name !== undefined) {
      if (!body.name.trim()) throw new HttpError(400, "the calendar needs a name");
      c.name = body.name.trim();
    }
    if (body.description !== undefined) c.description = body.description;
  }
  publish({ calendar: true });
  return calendarView(c);
}

export function deleteCalendar(id: number) {
  const c = getCalendar(id);
  if (c.role === "owner" && c.is_default) throw new HttpError(400, "the default calendar can't be deleted");
  db.calendars = db.calendars.filter((x) => x.id !== id);
  if (c.role === "owner") db.events = db.events.filter((e) => e.calendar_id !== id);
  publish({ calendar: true });
  return {};
}

export function sharing(id: number): CalendarSharing {
  const c = getCalendar(id);
  if (c.role !== "owner" || c.holiday_region) throw new HttpError(403, "only the owner can share this calendar");
  return {
    shares: c.shares,
    feed_url: c.has_feed ? `https://${"mail.example.com"}/ical/${c.id}demo${c.id * 7919}/basic.ics` : "",
  };
}

export function share(id: number, email: string, role: StoredCalendar["shares"][number]["role"]): CalendarSharing {
  sharing(id);
  const c = getCalendar(id);
  email = email.trim().toLowerCase();
  if (!/^[^@\s]+@[^@\s]+$/.test(email)) throw new HttpError(400, "enter an email address");
  if (isMine(email)) throw new HttpError(400, "this is your own calendar");
  const name = db.contacts.find((x) => x.email === email)?.name ?? "";
  const existing = c.shares.find((s) => s.email === email);
  if (existing) existing.role = role;
  else c.shares.push({ email, name, role });
  return sharing(id);
}

export function unshare(id: number, email: string): CalendarSharing {
  sharing(id);
  const c = getCalendar(id);
  c.shares = c.shares.filter((s) => s.email !== email.toLowerCase());
  return sharing(id);
}

export function setFeed(id: number, enabled: boolean): CalendarSharing {
  sharing(id);
  getCalendar(id).has_feed = enabled;
  return sharing(id);
}

// --- Events ---

const zoneOf = (e: StoredEvent) => (e.all_day ? "UTC" : e.time_zone || db.settings.calendar.time_zone || "UTC");

function canCountRule(r: RepeatRule): boolean {
  if (r.rest.length) return false;
  if (r.freq === "YEARLY") return !r.byDay.length && !r.byMonthDay.length;
  if (r.freq === "DAILY" || r.freq === "WEEKLY") {
    return !r.byMonthDay.length && r.byDay.every((d) => /^[A-Z]{2}$/.test(d));
  }
  return !(r.byDay.length && r.byMonthDay.length) && r.byDay.every((d) => /^(?:\+?[1-5]|-1)?[A-Z]{2}$/.test(d));
}

function precedingCount(e: StoredEvent, inst: number): number {
  if (!e.rrule) return 0;
  const r = parseRule(e.rrule, zoneOf(e));
  if (!r) return 0;
  const zone = zoneOf(e);
  const first = e.all_day ? { day: utcDay(e.start), minutes: 0 } : wallTime(e.start, zone);
  const target = e.all_day ? utcDay(inst) : wallTime(inst, zone).day;
  let count = 0;
  for (let d = first.day, i = 0; d <= target && i < 20000; d = addDays(d, 1), i++) {
    if (r.until && d > r.until) break;
    if (d !== first.day && !matches(r, d, first.day)) continue;
    const t = d === first.day ? e.start : e.all_day ? dayMillis(d) : fromWall(d, first.minutes, zone) + (e.start % 60_000 + 60_000) % 60_000;
    if (t >= inst) break;
    count++;
  }
  return count;
}

function rebaseInstant(t: number, inst: number, replacementStart: number, oldZone: string, newZone: string, allDay: boolean): number {
  if (allDay) {
    const delta = diffDays(utcDay(replacementStart), wallTime(inst, oldZone).day);
    return dayMillis(addDays(wallTime(t, oldZone).day, delta));
  }
  const delta = diffDays(wallTime(replacementStart, newZone).day, wallTime(inst, oldZone).day);
  const wall = wallTime(t, oldZone);
  const targetMinutes = wallTime(replacementStart, newZone).minutes;
  return fromWall(addDays(wall.day, delta), targetMinutes, newZone) + (replacementStart % 60_000 + 60_000) % 60_000;
}

function matches(r: RepeatRule, d: string, start: string): boolean {
  const wd = ruleDays[weekday(d)];
  const date = Number(d.slice(8));
  const months = (Number(d.slice(0, 4)) - Number(start.slice(0, 4))) * 12 + Number(d.slice(5, 7)) - Number(start.slice(5, 7));
  const dayMatch = (x: string) => {
    const m = /^([+-]?\d)?([A-Z]{2})$/.exec(x);
    if (!m || m[2] !== wd) return false;
    if (!m[1]) return true;
    const n = Number(m[1]);
    return n === -1 ? lastOfMonth(d) : Math.ceil(date / 7) === n;
  };
  switch (r.freq) {
    case "DAILY":
      return diffDays(d, start) % r.interval === 0 && (!r.byDay.length || r.byDay.some(dayMatch));
    case "WEEKLY": {
      const days = r.byDay.length ? r.byDay : [ruleDays[weekday(start)]];
      const weeks = Math.round(diffDays(startOfWeek(d, 1), startOfWeek(start, 1)) / 7);
      return days.includes(wd) && weeks % r.interval === 0;
    }
    case "MONTHLY":
      if (months % r.interval !== 0) return false;
      if (r.byMonthDay.length) return r.byMonthDay.some((n) => (n > 0 ? n === date : daysInMonth(d) + 1 + n === date));
      if (r.byDay.length) return r.byDay.some(dayMatch);
      return date === Number(start.slice(8));
    case "YEARLY":
      return months % (12 * r.interval) === 0 && date === Number(start.slice(8));
  }
}

/** The start times of the instances of e that overlap from..to. */
function occurrences(e: StoredEvent, from: number, to: number): number[] {
  const dur = e.end - e.start;
  const r = e.rrule ? parseRule(e.rrule, zoneOf(e)) : null;
  if (!r) return e.start < to && e.end > from ? [e.start] : [];
  const zone = zoneOf(e);
  const first = e.all_day ? { day: utcDay(e.start), minutes: 0 } : wallTime(e.start, zone);
  const last = e.all_day ? utcDay(to) : wallTime(to, zone).day;
  const out: number[] = [];
  let count = 0;
  for (let d = first.day, i = 0; d <= last && i < 20000; d = addDays(d, 1), i++) {
    if (r.until && d > r.until) break;
    if (d !== first.day && !matches(r, d, first.day)) continue;
    const t = d === first.day ? e.start : e.all_day ? dayMillis(d) : fromWall(d, first.minutes, zone) + (e.start % 60_000 + 60_000) % 60_000;
    if (r.count && ++count > r.count) break;
    if (e.cutoff !== undefined && t >= e.cutoff) break;
    if (e.exdates.includes(t)) continue;
    if (t < to && t + dur > from) out.push(t);
  }
  return out;
}

function eventView(e: StoredEvent, t = e.start): CalendarEvent {
  const cal = db.calendars.find((c) => c.id === e.calendar_id);
  return {
    id: e.id,
    calendar_id: e.calendar_id,
    uid: e.uid,
    instance: e.rrule ? iso(t) : undefined,
    kind: e.kind,
    title: e.title,
    description: e.description,
    location: e.location,
    start: iso(t),
    end: iso(t + e.end - e.start),
    all_day: e.all_day,
    time_zone: e.time_zone,
    rrule: e.rrule,
    recurring: !!e.rrule,
    repeat: e.rrule ? describeRule(e.rrule, zoneOf(e)) : "",
    busy: e.busy,
    status: e.status,
    organizer: e.organizer,
    organizer_name: e.organizer_name,
    invited_as: e.invited_as,
    my_status: e.my_status,
    guests: e.guests.map((g) => ({ ...g })),
    oof_decline: e.oof_decline,
    oof_message: e.oof_message,
    oof_reply: e.oof_reply,
    can_edit: !!cal?.can_edit && !e.invited_as,
  };
}

export function getEvent(id: number): StoredEvent {
  const e = db.events.find((x) => x.id === id);
  if (!e || !db.calendars.some((c) => c.id === e.calendar_id)) throw new HttpError(404, "not found");
  return e;
}

export function listEvents(p: URLSearchParams): { events: CalendarEvent[]; more: boolean } {
  const from = Date.parse(p.get("from") ?? "");
  const to = Date.parse(p.get("to") ?? "");
  if (Number.isNaN(from) || Number.isNaN(to)) throw new HttpError(400, "from and to must be times like 2006-01-02T15:04:05Z");
  if (to <= from || to - from > 400 * 86400_000) throw new HttpError(400, "to must be after from and at most 400 days later");
  let cals = db.calendars;
  if (p.has("calendars")) {
    const want = (p.get("calendars") ?? "").split(",").map(Number);
    cals = cals.filter((c) => want.includes(c.id));
  }
  const out: CalendarEvent[] = [];
  for (const c of cals) {
    const region = holidayRegions.find((r) => r.code === c.holiday_region);
    if (region) {
      for (let y = new Date(from).getUTCFullYear(); y <= new Date(to).getUTCFullYear(); y++) {
        for (const [md, title] of region.days) {
          const t = Date.parse(`${y}-${md}T00:00:00Z`);
          if (t < to && t + 86400_000 > from) {
            out.push({
              id: 0,
              calendar_id: c.id,
              uid: `holiday-${region.code}-${y}-${md}`,
              kind: "event",
              title,
              description: "Public holiday",
              location: "",
              start: iso(t),
              end: iso(t + 86400_000),
              all_day: true,
              time_zone: "",
              rrule: "",
              recurring: false,
              repeat: "",
              busy: false,
              status: "confirmed",
              organizer: "",
              organizer_name: "",
              invited_as: "",
              guests: [],
              oof_decline: "",
              oof_message: "",
              oof_reply: false,
              holiday: true,
              can_edit: false,
            });
          }
        }
      }
      continue;
    }
    for (const e of db.events) {
      if (e.calendar_id !== c.id) continue;
      for (const t of occurrences(e, from, to)) out.push(eventView(e, t));
    }
  }
  out.sort((a, b) => a.start.localeCompare(b.start));
  return { events: out, more: false };
}

export function eventJSON(id: number, instance: string | null): CalendarEvent {
  const e = getEvent(id);
  if (instance) {
    const t = Date.parse(instance);
    if (!Number.isNaN(t)) return eventView(e, t);
  }
  return eventView(e);
}

function writable(calendarId: number): StoredCalendar {
  const c = getCalendar(calendarId);
  if (!c.can_edit) throw new HttpError(403, "you can't change events in this calendar");
  return c;
}

function fromInput(e: StoredEvent, input: EventInput) {
  const start = Date.parse(input.start);
  const end = Date.parse(input.end);
  if (Number.isNaN(start) || Number.isNaN(end)) throw new HttpError(400, "start and end must be times");
  if (end <= start) throw new HttpError(400, "the event must end after it starts");
  if (input.rrule && !parseRule(input.rrule, input.time_zone || "UTC")) throw new HttpError(400, "the repeat rule is not valid");
  writable(input.calendar_id);
  Object.assign(e, {
    calendar_id: input.calendar_id,
    kind: input.kind,
    title: input.title,
    description: input.description,
    location: input.location,
    start,
    end,
    all_day: input.all_day,
    time_zone: input.time_zone,
    rrule: input.rrule,
    busy: input.busy,
    oof_decline: input.oof_decline,
    oof_message: input.oof_message,
    oof_reply: input.oof_reply,
  });
  const before = e.guests;
  e.guests = input.guests
    .filter((g) => !isMine(g.email))
    .map((g) => ({
      email: g.email.toLowerCase(),
      name: g.name,
      optional: g.optional,
      status: before.find((x) => x.email === g.email.toLowerCase())?.status ?? "needs-action",
    }));
  if (e.guests.length) {
    e.organizer = db.user.email;
    e.organizer_name = db.user.display_name;
  } else if (!e.invited_as) {
    e.organizer = "";
    e.organizer_name = "";
  }
  // Colleagues of the demo answer invitations a few seconds later.
  const answering = e.guests.filter((g) => g.status === "needs-action" && autoRepliers.includes(g.email));
  if (answering.length) {
    window.setTimeout(() => {
      answering.forEach((g) => (g.status = "accepted"));
      publish({ calendar: true });
    }, 3000);
  }
}

function blankEvent(): StoredEvent {
  return {
    id: newId(),
    calendar_id: 0,
    uid: `${crypto.randomUUID()}@example.com`,
    kind: "event",
    title: "",
    description: "",
    location: "",
    start: 0,
    end: 0,
    all_day: false,
    time_zone: "",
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
  };
}

export function createEvent(input: EventInput): CalendarEvent {
  const e = blankEvent();
  fromInput(e, input);
  db.events.push(e);
  publish({ calendar: true });
  return eventView(e);
}

export function updateEvent(id: number, input: EventInput, scope: EventScope, instance: string | null): CalendarEvent {
  const e = getEvent(id);
  if (e.invited_as) {
    // Guests only file the event in one of their calendars and show it as busy or free.
    writable(input.calendar_id);
    e.calendar_id = input.calendar_id;
    e.busy = input.busy;
    publish({ calendar: true });
    return eventView(e, instance ? Date.parse(instance) : e.start);
  }
  writable(e.calendar_id);
  const inst = instance ? Date.parse(instance) : NaN;
  if (!e.rrule || Number.isNaN(inst) || scope === "all" || (scope === "following" && inst <= e.start)) {
    const hadRecurrence = !!e.rrule;
    const replacement = { ...e, guests: e.guests.map((g) => ({ ...g })) };
    fromInput(replacement, input);
    const oldZone = zoneOf(e);
    const newZone = zoneOf(replacement);
    const oldStart = e.start;
    const oldEnd = e.end;
    const oldExdates = e.exdates;
    const oldCutoff = e.cutoff;
    const occurrenceDuration = oldEnd - oldStart;
    const reference = Number.isNaN(inst) ? oldStart : inst;
    const timingChanged =
      replacement.start !== reference ||
      replacement.end - replacement.start !== occurrenceDuration ||
      replacement.all_day !== e.all_day ||
      replacement.time_zone !== e.time_zone;
    let rebasedStart = replacement.start;
    let rebasedExdates = replacement.exdates;
    let rebasedCutoff = replacement.cutoff;
    if (timingChanged && e.rrule && replacement.rrule) {
      rebasedStart = rebaseInstant(e.start, reference, replacement.start, oldZone, newZone, replacement.all_day);
      rebasedExdates = e.exdates.map((t) => rebaseInstant(t, reference, replacement.start, oldZone, newZone, replacement.all_day));
      if (e.cutoff !== undefined) rebasedCutoff = rebaseInstant(e.cutoff, reference, replacement.start, oldZone, newZone, replacement.all_day);
    }
    Object.assign(e, replacement);
    if (timingChanged && e.rrule && replacement.rrule) {
      e.start = rebasedStart;
      e.end = e.start + (replacement.end - replacement.start);
      e.exdates = rebasedExdates;
      if (rebasedCutoff !== undefined) e.cutoff = rebasedCutoff;
      else delete e.cutoff;
    } else if (replacement.rrule) {
      if (hadRecurrence) {
        e.start = oldStart;
        e.end = oldEnd;
        e.exdates = oldExdates;
        if (oldCutoff !== undefined) e.cutoff = oldCutoff;
        else delete e.cutoff;
      } else {
        e.start = replacement.start;
        e.end = replacement.end;
        e.exdates = [];
        delete e.cutoff;
      }
    } else {
      e.start = replacement.start;
      e.end = replacement.end;
      e.exdates = [];
      delete e.cutoff;
    }
    publish({ calendar: true });
    return eventView(e, e.rrule ? replacement.start : e.start);
  }
  const split = blankEvent();
  if (scope === "this") {
    // Validate the replacement before excluding the original occurrence.
    fromInput(split, { ...input, rrule: "" });
    e.exdates.push(inst);
  } else {
    const oldRule = parseRule(e.rrule, zoneOf(e));
    const unchangedInputRule = parseRule(input.rrule, input.time_zone || "UTC");
    let splitInput = { ...input, rrule: input.rrule };
    if (oldRule?.count && canCountRule(oldRule) &&
      diffDays(wallTime(inst, zoneOf(e)).day, wallTime(e.start, zoneOf(e)).day) < 20000 &&
      unchangedInputRule && unchangedInputRule.count === oldRule.count) {
      unchangedInputRule.count = Math.max(1, unchangedInputRule.count - precedingCount(e, inst));
      splitInput = { ...splitInput, rrule: buildRule(unchangedInputRule) };
    }
    fromInput(split, splitInput);
    const oldZone = zoneOf(e);
    const splitZone = zoneOf(split);
    const movedExdates = e.exdates
      .filter((t) => t >= inst)
      .map((t) => rebaseInstant(t, inst, split.start, oldZone, splitZone, split.all_day));
    split.exdates = movedExdates;
    e.exdates = e.exdates.filter((t) => t < inst);
    e.cutoff = inst;
  }
  db.events.push(split);
  publish({ calendar: true });
  return eventView(split);
}

export function deleteEvent(id: number, scope: EventScope, instance: string | null) {
  const e = getEvent(id);
  if (!e.invited_as) writable(e.calendar_id);
  const inst = instance ? Date.parse(instance) : NaN;
  if (!e.rrule || Number.isNaN(inst) || scope === "all" || (scope === "following" && inst <= e.start)) {
    rememberInvite(id);
    db.events = db.events.filter((x) => x.id !== id);
  } else if (scope === "this") {
    e.exdates.push(inst);
  } else {
    e.cutoff = inst;
  }
  publish({ calendar: true });
  return {};
}

export function rsvp(id: number, status: PartStatus, instance: string | null): CalendarEvent {
  const e = getEvent(id);
  if (!e.invited_as) throw new HttpError(400, "you are not invited to this event");
  setMyStatus(e, status);
  publish({ calendar: true, messages: true });
  return eventView(e, instance ? Date.parse(instance) : e.start);
}

function setMyStatus(e: StoredEvent, status: PartStatus) {
  e.my_status = status;
  for (const g of e.guests) if (isMine(g.email)) g.status = status;
}

// --- Invitations in mail ---

export function inviteOf(m: StoredMessage): Invite | undefined {
  if (!m.inviteEventId) return undefined;
  const e = db.events.find((x) => x.id === m.inviteEventId) ?? removedInvites.get(m.inviteEventId);
  if (!e) return undefined;
  const inCalendar = db.events.includes(e) && db.calendars.some((c) => c.id === e.calendar_id);
  return {
    method: "REQUEST",
    uid: e.uid,
    title: e.title,
    start: iso(e.start),
    end: iso(e.end),
    all_day: e.all_day,
    time_zone: e.time_zone,
    when: formatWhen(e.start, e.end, e.all_day, zoneOf(e)),
    repeat: e.rrule ? describeRule(e.rrule, zoneOf(e)) : undefined,
    location: e.location,
    organizer: e.organizer,
    organizer_name: e.organizer_name,
    guests: e.guests,
    cancelled: false,
    event_id: inCalendar ? e.id : 0,
    calendar_id: inCalendar ? e.calendar_id : 0,
    my_status: e.my_status,
    event_cancelled: false,
    outdated: false,
    can_respond: true,
    can_add: !inCalendar,
  };
}

/** Invitation events the user deleted from the calendar; they stay known so that the mail can add them back. */
const removedInvites = new Map<number, StoredEvent>();

export function answerInvite(m: StoredMessage, status: PartStatus | "", _comment: string): Invite {
  const e = db.events.find((x) => x.id === m.inviteEventId) ?? removedInvites.get(m.inviteEventId ?? 0);
  if (!e) throw new HttpError(404, "not found");
  if (!db.events.includes(e)) {
    if (!db.calendars.some((c) => c.id === e.calendar_id)) e.calendar_id = db.calendars.find((c) => c.is_default && c.role === "owner")!.id;
    db.events.push(e);
    removedInvites.delete(e.id);
  }
  if (status) setMyStatus(e, status);
  publish({ calendar: true, messages: true });
  return inviteOf(m)!;
}

/** Remembers invitation events before they are deleted. */
function rememberInvite(id: number) {
  const e = db.events.find((x) => x.id === id);
  if (e?.invited_as && db.messages.some((m) => m.inviteEventId === id)) removedInvites.set(id, e);
}

// --- iCalendar files ---

function icsTime(t: number, allDay: boolean, zone?: string): string {
  const s = iso(t).replace(/[-:]/g, "");
  if (allDay) return `;VALUE=DATE:${s.slice(0, 8)}`;
  if (!zone || zone === "UTC") return `:${s}`;
  const wall = wallTime(t, zone);
  const hours = String(Math.floor(wall.minutes / 60)).padStart(2, "0");
  const minutes = String(wall.minutes % 60).padStart(2, "0");
  return `;TZID=${zone}:${wall.day.replaceAll("-", "")}T${hours}${minutes}${s.slice(13, 15)}`;
}

const icsText = (s: string) => s.replace(/\\/g, "\\\\").replace(/;/g, "\\;").replace(/,/g, "\\,").replace(/\n/g, "\\n");

function exportRule(rule: string, allDay: boolean, zone: string): string {
  if (allDay) return rule;
  return rule.replace(/(^|;)UNTIL=(\d{8})(?:T(\d{6})(Z?))?(?=;|$)/i, (match, prefix: string, day: string, time: string | undefined, z: string | undefined) => {
    if (z) return match;
    const date = `${day.slice(0, 4)}-${day.slice(4, 6)}-${day.slice(6, 8)}`;
    const minutes = time ? Number(time.slice(0, 2)) * 60 + Number(time.slice(2, 4)) : 1439;
    const seconds = time ? Number(time.slice(4, 6)) : 59;
    return `${prefix}UNTIL=${icsTime(fromWall(date, minutes, zone) + seconds * 1000, false).slice(1)}`;
  });
}

export function exportCalendar(id: number): Blob {
  const c = getCalendar(id);
  const lines = ["BEGIN:VCALENDAR", "VERSION:2.0", "PRODID:-//TitoMail//Demo//EN", `X-WR-CALNAME:${icsText(c.name)}`];
  for (const e of db.events.filter((x) => x.calendar_id === id)) {
    const zone = zoneOf(e);
    const eventZone = e.rrule && !e.all_day ? zone : undefined;
    lines.push("BEGIN:VEVENT", `UID:${e.uid}`, `DTSTAMP${icsTime(now(), false)}`, `DTSTART${icsTime(e.start, e.all_day, eventZone)}`, `DTEND${icsTime(e.end, e.all_day, eventZone)}`);
    lines.push(`SUMMARY:${icsText(e.title)}`);
    if (e.location) lines.push(`LOCATION:${icsText(e.location)}`);
    if (e.description) lines.push(`DESCRIPTION:${icsText(e.description)}`);
    if (e.rrule) {
      const r = parseRule(e.rrule, zone);
      if (r) {
        if (e.cutoff !== undefined && canCountRule(r) &&
          diffDays(wallTime(e.cutoff, zone).day, wallTime(e.start, zone).day) < 20000) {
          let count = 0;
          const first = e.all_day ? { day: utcDay(e.start), minutes: 0 } : wallTime(e.start, zone);
          const lastDay = e.all_day ? utcDay(e.cutoff) : wallTime(e.cutoff, zone).day;
          for (let d = first.day, i = 0; d <= lastDay && i < 20000; d = addDays(d, 1), i++) {
            if (r.until && d > r.until) break;
            if (d !== first.day && !matches(r, d, first.day)) continue;
            const t = d === first.day ? e.start : e.all_day ? dayMillis(d) : fromWall(d, first.minutes, zone) + (e.start % 60_000 + 60_000) % 60_000;
            if (t >= e.cutoff) break;
            if (r.count && count >= r.count) break;
            count++;
          }
          r.count = count > 0 ? count : 1;
          r.until = "";
          lines.push(`RRULE:${exportRule(buildRule(r), e.all_day, zone)}`);
        } else if (e.cutoff !== undefined && !r.count) {
          const cutoff = e.all_day
            ? icsTime(dayMillis(addDays(utcDay(e.cutoff), -1)), true).split(":")[1]
            : icsTime(e.cutoff - 1000, false).slice(1);
          const normalized = exportRule(e.rrule, e.all_day, zone);
          const until = /(?:^|;)UNTIL=([^;]+)/i.exec(normalized)?.[1];
          const existingUntil = until ? parseICSTime(`UNTIL:${until}`) : null;
          const effectiveUntil = existingUntil && existingUntil.t < (e.all_day ? dayMillis(addDays(utcDay(e.cutoff), -1)) : e.cutoff - 1000)
            ? until
            : cutoff;
          const rule = normalized.replace(/(?:^|;)UNTIL=[^;]*/i, "");
          lines.push(`RRULE:${rule};UNTIL=${effectiveUntil}`);
        } else {
          lines.push(`RRULE:${exportRule(e.rrule, e.all_day, zone)}`);
        }
      } else {
        lines.push(`RRULE:${e.rrule}`);
      }
    }
    if (e.exdates.length) {
      const prefix = e.all_day ? ";VALUE=DATE" : eventZone && eventZone !== "UTC" ? `;TZID=${eventZone}` : "";
      const values = e.exdates.map((t) => {
        const s = icsTime(t, e.all_day, eventZone);
        return s.slice(s.lastIndexOf(":") + 1);
      });
      lines.push(`EXDATE${prefix}:${values.join(",")}`);
    }
    lines.push("END:VEVENT");
  }
  lines.push("END:VCALENDAR", "");
  return new Blob([lines.join("\r\n")], { type: "text/calendar" });
}

function parseICSTime(prop: string): { t: number; allDay: boolean; zone: string } | null {
  const value = prop.slice(prop.lastIndexOf(":") + 1).trim();
  const m = /^(\d{4})(\d{2})(\d{2})(?:T(\d{2})(\d{2})(\d{2})(Z?))?$/.exec(value);
  if (!m) return null;
  if (!m[4]) return { t: Date.UTC(+m[1], +m[2] - 1, +m[3]), allDay: true, zone: "" };
  const wall = `${m[1]}-${m[2]}-${m[3]}`;
  const minutes = +m[4] * 60 + +m[5];
  if (m[7]) return { t: Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]), allDay: false, zone: "UTC" };
  const params = prop.slice(0, prop.indexOf(":"));
  const tzid = /(?:^|;)TZID=([^;]+)/i.exec(params)?.[1].replace(/^"([^"]*)"$/, "$1");
  if (tzid && !isValidZone(tzid)) return null;
  const zone = tzid || db.settings.calendar.time_zone || "UTC";
  return { t: fromWall(wall, minutes, zone) + Number(m[6]) * 1000, allDay: false, zone };
}

export async function importCalendar(id: number, file: Blob): Promise<ImportResult> {
  writable(id);
  const text = (await file.text()).replace(/\r?\n[ \t]/g, "");
  const res: ImportResult = { added: 0, updated: 0, skipped: 0 };
  for (const block of text.split("BEGIN:VEVENT").slice(1)) {
    const props = block.split("END:VEVENT")[0].split(/\r?\n/).filter(Boolean);
    const get = (name: string) => props.find((p) => p.toUpperCase().startsWith(name + ":") || p.toUpperCase().startsWith(name + ";"));
    const value = (name: string) => {
      const p = get(name);
      return p ? p.slice(p.indexOf(":") + 1).replace(/\\n/gi, "\n").replace(/\\([,;\\])/g, "$1") : "";
    };
    const start = get("DTSTART") ? parseICSTime(get("DTSTART")!) : null;
    if (!start) {
      res.skipped++;
      continue;
    }
    const endProp = get("DTEND");
    const end = endProp ? parseICSTime(endProp) : null;
    const uid = value("UID") || `${crypto.randomUUID()}@example.com`;
    const existing = db.events.find((e) => e.uid === uid && e.calendar_id === id);
    const e = existing ?? blankEvent();
    const exdates: number[] = [];
    let invalidExdate = false;
    for (const prop of props.filter((p) => p.toUpperCase().startsWith("EXDATE"))) {
      const prefix = prop.slice(prop.indexOf(":") + 1);
      for (const part of prefix.split(",")) {
        const parsed = parseICSTime(prop.slice(0, prop.indexOf(":")) + ":" + part.trim());
        if (parsed) exdates.push(parsed.t);
        else invalidExdate = true;
      }
    }
    if (invalidExdate) {
      res.skipped++;
      continue;
    }
    Object.assign(e, {
      calendar_id: id,
      uid,
      title: value("SUMMARY"),
      description: value("DESCRIPTION"),
      location: value("LOCATION"),
      start: start.t,
      end: end && end.t > start.t ? end.t : start.t + (start.allDay ? 86400_000 : 3600_000),
      all_day: start.allDay,
      time_zone: start.allDay ? "" : start.zone,
      rrule: value("RRULE"),
      exdates,
      cutoff: undefined,
    });
    if (existing) res.updated++;
    else {
      db.events.push(e);
      res.added++;
    }
  }
  publish({ calendar: true });
  return res;
}
