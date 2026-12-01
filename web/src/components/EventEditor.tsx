import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { AlignLeft, CalendarDays, Clock, MapPin, Plane, Users, X } from "lucide-react";
import { api } from "../api";
import { calendarName, useCalendar, writableCalendars, type NewEventInit } from "../calendarContext";
import {
  addDays,
  addMonths,
  allZones,
  buildRule,
  dayMillis,
  diffDays,
  formatDay,
  fromWall,
  isValidZone,
  isoInZone,
  lastOfMonth,
  MINUTE,
  ordinal,
  parseRule,
  repeatPresets,
  ruleDays,
  startOfWeek,
  today,
  utcDay,
  wallTime,
  weekOfMonth,
  weekday,
  zoneOption,
  type Freq,
  type RepeatRule,
} from "../calendarTime";
import { keys } from "../queries";
import { useSession } from "../session";
import type { Address, CalendarEvent, EventInput, EventKind, EventScope, OOFDecline, PartStatus } from "../types";
import { isValidEmail } from "../util";
import { eventTitle } from "./CalendarViews";
import { Avatar } from "./common";
import { Modal, useDialogs } from "./Dialog";
import { StatusBadge } from "./EventDetails";
import { RecipientField } from "./Recipients";
import { useToast } from "./Toasts";

interface Guest {
  email: string;
  name: string;
  optional: boolean;
  status?: PartStatus;
}

/** The event being edited, with times as wall times in zone. */
interface Draft {
  kind: EventKind;
  title: string;
  description: string;
  location: string;
  allDay: boolean;
  zone: string;
  startDay: string;
  startMin: number;
  /** The last day of all-day events. */
  endDay: string;
  endMin: number;
  rrule: string;
  guests: Guest[];
  calendarId: number;
  /** null until the user picks, so all-day events default to free. */
  busy: boolean | null;
  oofDecline: OOFDecline;
  oofMessage: string;
  oofReply: boolean;
}

const pad = (n: number) => String(n).padStart(2, "0");
const timeValue = (m: number) => `${pad(Math.floor(m / 60) % 24)}:${pad(m % 60)}`;

function parseTime(s: string): number | null {
  const m = /^(\d{1,2}):(\d{2})/.exec(s);
  return m ? Math.min(23 * 60 + 59, Number(m[1]) * 60 + Number(m[2])) : null;
}

/** The wall time delta minutes after day at min. */
function shift(day: string, min: number, delta: number): { day: string; min: number } {
  const m = min + delta;
  const days = Math.floor(m / 1440);
  return { day: addDays(day, days), min: m - days * 1440 };
}

function wallMinutes(d: Pick<Draft, "startDay" | "startMin" | "endDay" | "endMin">): number {
  return (dayMillis(d.endDay) - dayMillis(d.startDay)) / MINUTE + d.endMin - d.startMin;
}

/** Where a new event on day starts: the next half hour today, or 9 AM. */
function defaultStart(day: string, zone: string): number {
  if (day !== today(zone)) return 9 * 60;
  const now = wallTime(Date.now(), zone).minutes;
  return Math.min(Math.ceil((now + 1) / 30) * 30, 23 * 60 + 30);
}

const defaultOOFMessage = "I'm out of the office and will reply when I'm back.";

function newDraft(init: NewEventInit, zone: string, duration: number, calendarId: number): Draft {
  const kind = init.kind ?? "event";
  const base = {
    kind,
    title: init.title ?? (kind === "out_of_office" ? "Out of office" : ""),
    description: "",
    location: "",
    zone,
    rrule: "",
    guests: [],
    calendarId,
    busy: null,
    oofDecline: "new" as OOFDecline,
    oofMessage: defaultOOFMessage,
    oofReply: false,
  };
  if (init.start != null) {
    const a = wallTime(init.start, zone);
    const b = wallTime(init.end ?? init.start + duration * MINUTE, zone);
    return { ...base, allDay: false, startDay: a.day, startMin: a.minutes, endDay: b.day, endMin: b.minutes };
  }
  const day = init.day ?? today(zone);
  const startMin = defaultStart(day, zone);
  const end = shift(day, startMin, duration);
  if (init.allDay) {
    const last = init.lastDay && init.lastDay >= day ? init.lastDay : day;
    return { ...base, allDay: true, startDay: day, startMin, endDay: last, endMin: end.min };
  }
  return { ...base, allDay: false, startDay: day, startMin, endDay: end.day, endMin: end.min };
}

function eventDraft(ev: CalendarEvent, fallbackZone: string, duration: number): Draft {
  const zone = ev.time_zone && isValidZone(ev.time_zone) ? ev.time_zone : fallbackZone;
  const start = Date.parse(ev.start);
  const end = Date.parse(ev.end);
  const base = {
    kind: ev.kind,
    title: ev.title,
    description: ev.description,
    location: ev.location,
    zone,
    rrule: ev.rrule,
    guests: ev.guests.map((g) => ({ email: g.email, name: g.name, optional: g.optional, status: g.status })),
    calendarId: ev.calendar_id,
    busy: ev.busy,
    oofDecline: ev.oof_decline,
    oofMessage: ev.kind === "out_of_office" ? ev.oof_message : defaultOOFMessage,
    oofReply: ev.oof_reply,
  };
  if (ev.all_day) {
    const first = utcDay(start);
    const last = addDays(utcDay(end), -1);
    const startMin = 9 * 60;
    return { ...base, allDay: true, startDay: first, startMin, endDay: last < first ? first : last, endMin: startMin + duration };
  }
  const a = wallTime(start, zone);
  const b = wallTime(end, zone);
  return { ...base, allDay: false, startDay: a.day, startMin: a.minutes, endDay: b.day, endMin: b.minutes };
}

/** Keeps a repeat preset that depends on the weekday in step with the start day. */
function followPreset(rule: string, from: string, to: string): string {
  const i = repeatPresets(from).findIndex((p) => p.rule === rule);
  return i === 2 || i === 3 ? repeatPresets(to)[i].rule : rule;
}

const units: Record<Freq, string> = { DAILY: "day", WEEKLY: "week", MONTHLY: "month", YEARLY: "year" };

/** The weekday names, Sunday first. */
function weekdayNames(style: "weekdayLong" | "weekdayNarrow"): string[] {
  const sunday = startOfWeek("2030-01-01", 0);
  return ruleDays.map((_, i) => formatDay(addDays(sunday, i), style));
}

function describeDay(d: string): string {
  const m = /^(-?\d*)([A-Z]{2})$/.exec(d);
  const i = m ? ruleDays.indexOf(m[2] as (typeof ruleDays)[number]) : -1;
  if (!m || i < 0) return d;
  const name = weekdayNames("weekdayLong")[i];
  return m[1] ? `the ${ordinal(Number(m[1]))} ${name}` : name;
}

/** A repeat rule in words, for rules that aren't presets. */
export function describeRule(rule: string, zone: string): string {
  const r = parseRule(rule, zone);
  if (!r) return "Custom";
  let s = r.interval > 1 ? `Every ${r.interval} ${units[r.freq]}s` : `Every ${units[r.freq]}`;
  if (r.byDay.length) s += " on " + r.byDay.map(describeDay).join(", ");
  if (r.byMonthDay.length) s += " on day " + r.byMonthDay.join(", ");
  if (r.count) s += `, ${r.count} times`;
  else if (r.until) s += `, until ${formatDay(r.until, "monthDayYear")}`;
  return s;
}

function RepeatBuilder({ rule, day, zone, onChange }: { rule: string; day: string; zone: string; onChange: (rule: string) => void }) {
  const wd = weekday(day);
  const nth = weekOfMonth(day);
  const r: RepeatRule = parseRule(rule, zone) ?? {
    freq: "WEEKLY",
    interval: 1,
    byDay: [ruleDays[wd]],
    byMonthDay: [],
    count: 0,
    until: "",
    rest: [],
  };
  const set = (patch: Partial<RepeatRule>) => onChange(buildRule({ ...r, ...patch }));
  const long = weekdayNames("weekdayLong");
  const narrow = weekdayNames("weekdayNarrow");
  const monthly = r.byDay.length === 1 ? (r.byDay[0].startsWith("-1") && nth !== -1 ? "last" : "nth") : "day";
  const ends = r.count > 0 ? "count" : r.until ? "until" : "never";
  return (
    <div className="repeat-builder" role="group" aria-label="Custom repeat">
      <div className="rb-line">
        <span id="rb-every">Repeat every</span>
        <input
          type="number"
          min={1}
          max={99}
          aria-labelledby="rb-every"
          value={r.interval}
          onChange={(e) => set({ interval: Math.min(99, Math.max(1, Number(e.target.value) || 1)) })}
        />
        <select
          aria-label="Repeat unit"
          value={r.freq}
          onChange={(e) => {
            const freq = e.target.value as Freq;
            set({ freq, byDay: freq === "WEEKLY" ? [ruleDays[wd]] : [], byMonthDay: [] });
          }}
        >
          {(Object.keys(units) as Freq[]).map((f) => (
            <option key={f} value={f}>
              {units[f] + (r.interval > 1 ? "s" : "")}
            </option>
          ))}
        </select>
      </div>
      {r.freq === "WEEKLY" && (
        <div className="rb-days" role="group" aria-label="Repeat on">
          {ruleDays.map((d, i) => {
            const on = r.byDay.includes(d);
            return (
              <button
                key={d}
                type="button"
                aria-label={long[i]}
                aria-pressed={on}
                className={on ? "on" : ""}
                onClick={() => {
                  const next = on ? r.byDay.filter((x) => x !== d) : [...r.byDay, d];
                  if (next.length) set({ byDay: ruleDays.filter((x) => next.includes(x)) });
                }}
              >
                {narrow[i]}
              </button>
            );
          })}
        </div>
      )}
      {r.freq === "MONTHLY" && (
        <select
          aria-label="Day of the month"
          value={monthly}
          onChange={(e) => {
            const v = e.target.value;
            set({ byMonthDay: [], byDay: v === "day" ? [] : [`${v === "last" ? -1 : nth}${ruleDays[wd]}`] });
          }}
        >
          <option value="day">Monthly on day {Number(day.slice(8))}</option>
          <option value="nth">
            Monthly on the {ordinal(nth)} {long[wd]}
          </option>
          {nth !== -1 && lastOfMonth(day) && <option value="last">Monthly on the last {long[wd]}</option>}
        </select>
      )}
      <fieldset className="rb-ends">
        <legend>Ends</legend>
        <label className="check">
          <input type="radio" name="rb-ends" checked={ends === "never"} onChange={() => set({ count: 0, until: "" })} />
          Never
        </label>
        <div className="check">
          <input
            type="radio"
            name="rb-ends"
            id="rb-ends-until"
            checked={ends === "until"}
            onChange={() => set({ count: 0, until: addMonths(day, 3) })}
          />
          <label htmlFor="rb-ends-until">On</label>
          <input
            type="date"
            aria-label="Last day"
            min={day}
            disabled={ends !== "until"}
            value={r.until}
            onChange={(e) => e.target.value && set({ count: 0, until: e.target.value })}
          />
        </div>
        <div className="check">
          <input type="radio" name="rb-ends" id="rb-ends-count" checked={ends === "count"} onChange={() => set({ count: 10, until: "" })} />
          <label htmlFor="rb-ends-count">After</label>
          <input
            type="number"
            aria-label="Occurrences"
            min={1}
            max={999}
            disabled={ends !== "count"}
            value={r.count || 10}
            onChange={(e) => set({ count: Math.min(999, Math.max(1, Number(e.target.value) || 1)), until: "" })}
          />
          <span>occurrences</span>
        </div>
      </fieldset>
    </div>
  );
}

function Row({ icon, children, label }: { icon: ReactNode; children: ReactNode; label?: string }) {
  return (
    <div className="ee-row" role={label ? "group" : undefined} aria-label={label}>
      <span className="ee-icon" aria-hidden="true">
        {icon}
      </span>
      <div className="ee-field">{children}</div>
    </div>
  );
}

export function EventEditor({ event, init, onClose }: { event?: CalendarEvent; init?: NewEventInit; onClose: () => void }) {
  const cal = useCalendar();
  const session = useSession();
  const qc = useQueryClient();
  const toast = useToast();
  const dialogs = useDialogs();
  const duration = cal.settings.default_duration;
  const defaultCalendar = cal.calendars.find((c) => c.role === "owner" && c.is_default)?.id ?? writableCalendars(cal.calendars)[0]?.id ?? 0;
  const [initial] = useState<Draft>(() =>
    event ? eventDraft(event, cal.zone, duration) : newDraft(init ?? {}, cal.zone, duration, defaultCalendar),
  );
  const [d, setDraft] = useState(initial);
  const [dirty, setDirty] = useState(false);
  const [saving, setSaving] = useState(false);
  const [customRepeat, setCustomRepeat] = useState(false);
  const [showZone, setShowZone] = useState(d.zone !== cal.zone);
  const update = (patch: Partial<Draft>) => {
    setDraft((old) => ({ ...old, ...patch }));
    setDirty(true);
  };

  const invitation = !!event?.invited_as;
  const oof = d.kind === "out_of_office";
  const current = event ? cal.byId.get(event.calendar_id) : undefined;
  // Meetings send mail as the owner of the calendar, so only owners add guests.
  const canInvite = !oof && !invitation && (!current || current.role === "owner");
  const ownerOnly = invitation || oof || d.guests.length > 0 || !!event?.organizer;
  const options = writableCalendars(cal.calendars, ownerOnly);
  const calendarId = options.some((c) => c.id === d.calendarId) ? d.calendarId : (options[0]?.id ?? 0);
  const color = cal.byId.get(calendarId)?.color ?? "#1a73e8";
  const busy = oof || (d.busy ?? !d.allDay);
  const presets = repeatPresets(d.startDay);
  const preset = presets.findIndex((p) => p.rule === d.rrule);
  const zones = useMemo(() => (showZone ? allZones() : []), [showZone]);

  const start = d.allDay ? dayMillis(d.startDay) : fromWall(d.startDay, d.startMin, d.zone);
  const end = d.allDay ? dayMillis(addDays(d.endDay, 1)) : fromWall(d.endDay, d.endMin, d.zone);
  const error = end < start ? "The event ends before it starts." : d.allDay && d.endDay < d.startDay ? "The event ends before it starts." : "";

  const setStart = (day: string, min: number) => {
    if (d.allDay) {
      const endDay = addDays(day, diffDays(d.endDay, d.startDay));
      update({ startDay: day, endDay, rrule: followPreset(d.rrule, d.startDay, day) });
      return;
    }
    const e = shift(day, min, wallMinutes(d));
    update({ startDay: day, startMin: min, endDay: e.day, endMin: e.min, rrule: followPreset(d.rrule, d.startDay, day) });
  };

  const toggleAllDay = (allDay: boolean) => {
    if (allDay) {
      const last = d.endMin === 0 && d.endDay > d.startDay ? addDays(d.endDay, -1) : d.endDay;
      update({ allDay, endDay: last < d.startDay ? d.startDay : last });
    } else {
      const e = shift(d.startDay, d.startMin, duration);
      update({ allDay, endDay: d.endDay > d.startDay ? d.endDay : e.day, endMin: e.min });
    }
  };

  const addGuests = (list: Address[]) => {
    const have = new Set(d.guests.map((g) => g.email.toLowerCase()));
    const add: Guest[] = [];
    for (const a of list) {
      const email = a.address.trim();
      const key = email.toLowerCase();
      if (!isValidEmail(email)) {
        toast.show({ message: `“${email}” is not a valid email address.`, error: true });
        continue;
      }
      if (session.mine.has(key) || have.has(key)) continue;
      have.add(key);
      add.push({ email, name: a.name, optional: false });
    }
    if (add.length) update({ guests: [...d.guests, ...add] });
  };

  const body = (notify: boolean, rrule: string): EventInput => ({
    calendar_id: calendarId,
    kind: d.kind,
    title: d.title.trim(),
    description: oof ? "" : d.description,
    location: oof ? "" : d.location.trim(),
    start: d.allDay ? `${d.startDay}T00:00:00Z` : isoInZone(start, d.zone),
    end: d.allDay ? `${addDays(d.endDay, 1)}T00:00:00Z` : isoInZone(end, d.zone),
    all_day: d.allDay,
    time_zone: d.zone,
    rrule,
    busy,
    guests: (canInvite ? d.guests : (event?.guests ?? [])).map((g) => ({ email: g.email, name: g.name, optional: g.optional })),
    oof_decline: oof ? d.oofDecline : "",
    oof_message: oof ? d.oofMessage : "",
    oof_reply: oof && d.oofReply,
    notify,
  });

  const close = async () => {
    if (dirty && !saving) {
      const ok = await dialogs.confirm({ title: "Discard unsaved changes?", confirmLabel: "Discard", danger: true });
      if (!ok) return;
    }
    onClose();
  };

  const save = async (e: FormEvent) => {
    e.preventDefault();
    if (error || saving) return;
    let scope: EventScope = "all";
    if (event?.recurring && !invitation) {
      // Moving the start keeps weekday presets in step; that alone is no change of the rule.
      const ruleEdited = d.rrule !== initial.rrule && d.rrule !== followPreset(initial.rrule, initial.startDay, d.startDay);
      const wholeOnly = ruleEdited || calendarId !== event.calendar_id || d.allDay !== event.all_day;
      const s = await cal.askScope(
        oof ? "Change a recurring out-of-office event" : "Change a recurring event",
        wholeOnly ? ["following", "all"] : ["this", "following", "all"],
      );
      if (!s) return;
      scope = s;
    }
    let notify = true;
    if (!invitation && canInvite && (d.guests.length > 0 || (event?.guests.length ?? 0) > 0)) {
      const send = await cal.askNotify(
        event
          ? {
              title: "Send update emails?",
              message: "Let the guests know about the changes to this event?",
              send: "Send",
              dontSend: "Don't send",
            }
          : { title: "Send invitations?", message: "Email invitations to the guests of this event?", send: "Send", dontSend: "Don't send" },
      );
      if (send === null) return;
      notify = send;
    }
    setSaving(true);
    try {
      const rrule = scope === "this" && event ? event.rrule : d.rrule;
      const saved = event
        ? await api.updateEvent(event.id, body(notify, rrule), scope, event.instance)
        : await api.createEvent(body(notify, rrule));
      cal.setHidden(saved.calendar_id, false);
      void qc.invalidateQueries({ queryKey: keys.events });
      toast.show({ message: event ? "Event saved." : oof ? "Out of office scheduled." : "Event created." });
      onClose();
    } catch (err) {
      toast.error(err);
      setSaving(false);
    }
  };

  const title = event ? (invitation ? eventTitle(event) : oof ? "Edit out of office" : "Edit event") : oof ? "New out of office" : "New event";

  return (
    <Modal
      title={title}
      onClose={() => void close()}
      className="event-editor"
      footer={
        <>
          <button type="button" className="btn" onClick={() => void close()}>
            Cancel
          </button>
          <button type="submit" form="event-form" className="btn primary" disabled={saving || !!error}>
            {saving ? "Saving…" : "Save"}
          </button>
        </>
      }
    >
      <form id="event-form" className="ee-form" onSubmit={(e) => void save(e)} noValidate>
        {!event && (
          <div className="seg-buttons" role="group" aria-label="Type">
            {(
              [
                ["event", "Event"],
                ["out_of_office", "Out of office"],
              ] as const
            ).map(([k, label]) => (
              <button
                key={k}
                type="button"
                aria-pressed={d.kind === k}
                onClick={() => {
                  if (k === d.kind) return;
                  const keepTitle = d.title && d.title !== "Out of office";
                  update({ kind: k, title: keepTitle ? d.title : k === "out_of_office" ? "Out of office" : "" });
                }}
              >
                {k === "out_of_office" && <Plane size={16} />}
                {label}
              </button>
            ))}
          </div>
        )}
        {invitation ? (
          <p className="muted ee-note">
            You are a guest of this event, so only where it is shown and whether you are busy can change here.
          </p>
        ) : (
          <input
            className="ee-title"
            aria-label="Title"
            placeholder="Add title"
            value={d.title}
            maxLength={500}
            autoFocus
            onChange={(e) => update({ title: e.target.value })}
          />
        )}
        {!invitation && (
          <Row icon={<Clock size={20} />} label="Time">
            <div className="ee-times">
              <input
                type="date"
                aria-label="Start date"
                value={d.startDay}
                onChange={(e) => e.target.value && setStart(e.target.value, d.startMin)}
              />
              {!d.allDay && (
                <input
                  type="time"
                  aria-label="Start time"
                  value={timeValue(d.startMin)}
                  onChange={(e) => {
                    const m = parseTime(e.target.value);
                    if (m != null) setStart(d.startDay, m);
                  }}
                />
              )}
              <span className="ee-dash">to</span>
              {!d.allDay && (
                <input
                  type="time"
                  aria-label="End time"
                  value={timeValue(d.endMin)}
                  onChange={(e) => {
                    const m = parseTime(e.target.value);
                    if (m != null) update({ endMin: m });
                  }}
                />
              )}
              <input
                type="date"
                aria-label="End date"
                min={d.startDay}
                value={d.endDay}
                onChange={(e) => e.target.value && update({ endDay: e.target.value })}
              />
            </div>
            {error && (
              <p className="error-text" role="alert">
                {error}
              </p>
            )}
            <div className="ee-options">
              <label className="check">
                <input type="checkbox" checked={d.allDay} onChange={(e) => toggleAllDay(e.target.checked)} />
                All day
              </label>
              {!d.allDay && !showZone && (
                <button type="button" className="link-btn" onClick={() => setShowZone(true)}>
                  Time zone
                </button>
              )}
            </div>
            {!d.allDay && showZone && (
              <label className="field">
                <span>Event time zone</span>
                <select value={d.zone} onChange={(e) => update({ zone: e.target.value })}>
                  {!zones.includes(d.zone) && <option value={d.zone}>{zoneOption(d.zone)}</option>}
                  {zones.map((z) => (
                    <option key={z} value={z}>
                      {zoneOption(z)}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <select
              aria-label="Repeat"
              className="ee-repeat"
              value={customRepeat ? "custom" : preset >= 0 ? String(preset) : "rule"}
              onChange={(e) => {
                const v = e.target.value;
                if (v === "custom") {
                  setCustomRepeat(true);
                  if (!d.rrule) update({ rrule: `FREQ=WEEKLY;BYDAY=${ruleDays[weekday(d.startDay)]}` });
                } else if (v !== "rule") {
                  setCustomRepeat(false);
                  update({ rrule: presets[Number(v)].rule });
                }
              }}
            >
              {presets.map((p, i) => (
                <option key={i} value={i}>
                  {p.label}
                </option>
              ))}
              {preset < 0 && !customRepeat && (
                <option value="rule">{event && d.rrule === event.rrule && event.repeat ? event.repeat : describeRule(d.rrule, d.zone)}</option>
              )}
              <option value="custom">Custom…</option>
            </select>
            {customRepeat && <RepeatBuilder rule={d.rrule} day={d.startDay} zone={d.zone} onChange={(rrule) => update({ rrule })} />}
          </Row>
        )}
        {canInvite && (
          <Row icon={<Users size={20} />} label="Guests">
            <RecipientField label="Add guests" value={[]} onChange={addGuests} />
            {d.guests.length > 0 && (
              <ul className="ee-guests">
                {d.guests.map((g, i) => (
                  <li key={g.email.toLowerCase()}>
                    <span className="evd-avatar">
                      <Avatar address={{ name: g.name, address: g.email }} size={28} />
                      {g.status && <StatusBadge status={g.status} />}
                    </span>
                    <span className="ee-guest-name" title={g.email}>
                      {g.name || g.email}
                      {g.optional && <span className="muted small"> · Optional</span>}
                    </span>
                    <button
                      type="button"
                      className="link-btn small"
                      aria-pressed={g.optional}
                      aria-label={`${g.optional ? "Make required" : "Make optional"}: ${g.email}`}
                      onClick={() => update({ guests: d.guests.map((x, j) => (j === i ? { ...x, optional: !x.optional } : x)) })}
                    >
                      {g.optional ? "Make required" : "Make optional"}
                    </button>
                    <button
                      type="button"
                      className="icon-btn tiny"
                      aria-label={`Remove ${g.email}`}
                      onClick={() => update({ guests: d.guests.filter((_, j) => j !== i) })}
                    >
                      <X size={14} />
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </Row>
        )}
        {!oof && !invitation && (
          <Row icon={<MapPin size={20} />}>
            <input aria-label="Location" placeholder="Add location" value={d.location} maxLength={500} onChange={(e) => update({ location: e.target.value })} />
          </Row>
        )}
        {oof && (
          <Row icon={<Plane size={20} />} label="Out of office">
            <label className="field">
              <span>Invitations during this time</span>
              <select value={d.oofDecline} onChange={(e) => update({ oofDecline: e.target.value as OOFDecline })}>
                <option value="">Don't decline</option>
                <option value="new">Decline new invitations</option>
                <option value="all">Decline new and existing invitations</option>
              </select>
            </label>
            <label className="field">
              <span>Message</span>
              <textarea rows={3} maxLength={2000} value={d.oofMessage} onChange={(e) => update({ oofMessage: e.target.value })} />
            </label>
            <label className="check">
              <span className="switch">
                <input type="checkbox" checked={d.oofReply} onChange={(e) => update({ oofReply: e.target.checked })} />
                <span />
              </span>
              Automatically reply to email with this message
            </label>
            <p className="muted small ee-note">
              The message goes with declined invitations{d.oofReply ? " and automatic replies" : ""}. A vacation responder that is on takes
              precedence over automatic replies.
            </p>
          </Row>
        )}
        <Row icon={<CalendarDays size={20} />} label="Calendar">
          <div className="ee-inline">
            <span className="ee-dot" style={{ background: color }} aria-hidden="true" />
            <select aria-label="Calendar" value={calendarId} onChange={(e) => update({ calendarId: Number(e.target.value) })}>
              {options.map((c) => (
                <option key={c.id} value={c.id}>
                  {calendarName(c)}
                  {c.role !== "owner" ? ` (${c.owner_email})` : ""}
                </option>
              ))}
            </select>
            {!oof && (
              <select aria-label="Show as" value={busy ? "busy" : "free"} onChange={(e) => update({ busy: e.target.value === "busy" })}>
                <option value="busy">Busy</option>
                <option value="free">Free</option>
              </select>
            )}
          </div>
          {ownerOnly && !invitation && options.length < writableCalendars(cal.calendars).length && (
            <p className="muted small ee-note">
              {oof ? "Out-of-office events" : "Events with guests"} can only be in your own calendars.
            </p>
          )}
        </Row>
        {!oof && !invitation && (
          <Row icon={<AlignLeft size={20} />}>
            <textarea
              aria-label="Description"
              placeholder="Add description"
              rows={4}
              maxLength={20000}
              value={d.description}
              onChange={(e) => update({ description: e.target.value })}
            />
          </Row>
        )}
      </form>
    </Modal>
  );
}
