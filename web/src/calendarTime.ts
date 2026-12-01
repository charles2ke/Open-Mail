/**
 * Dates and time zones for the calendar. Days are civil dates written like
 * 2030-12-25 and computed in UTC, so they never shift with the zone of the
 * browser. Instants (milliseconds since the epoch) are turned into wall
 * times of IANA zones and back with Intl.
 */

export const MINUTE = 60_000;
export const HOUR = 60 * MINUTE;
export const DAY = 24 * HOUR;

const pad = (n: number, width = 2) => String(n).padStart(width, "0");

function dayDate(day: string): Date {
  return new Date(`${day}T00:00:00Z`);
}

function toDay(d: Date): string {
  return `${pad(d.getUTCFullYear(), 4)}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`;
}

/** Midnight UTC of a day, as all-day events are stored. */
export function dayMillis(day: string): number {
  return dayDate(day).getTime();
}

/** The day of an instant in UTC, such as the start of an all-day event. */
export function utcDay(t: number | string): string {
  return toDay(new Date(t));
}

export function addDays(day: string, n: number): string {
  const d = dayDate(day);
  d.setUTCDate(d.getUTCDate() + n);
  return toDay(d);
}

/** The day of the week, 0 for Sunday. */
export function weekday(day: string): number {
  return dayDate(day).getUTCDay();
}

/** The number of days from b to a. */
export function diffDays(a: string, b: string): number {
  return Math.round((dayMillis(a) - dayMillis(b)) / DAY);
}

export function startOfWeek(day: string, weekStart: number): string {
  return addDays(day, -((weekday(day) - weekStart + 7) % 7));
}

export function startOfMonth(day: string): string {
  return day.slice(0, 8) + "01";
}

export function daysInMonth(day: string): number {
  const d = dayDate(day);
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 0)).getUTCDate();
}

/** The same day n months later, or the last day of that month if it is shorter. */
export function addMonths(day: string, n: number): string {
  const d = dayDate(day);
  const want = d.getUTCDate();
  d.setUTCDate(1);
  d.setUTCMonth(d.getUTCMonth() + n);
  d.setUTCDate(Math.min(want, daysInMonth(toDay(d))));
  return toDay(d);
}

/** Every day from first up to and including last. */
export function daysFrom(first: string, last: string): string[] {
  const out: string[] = [];
  for (let d = first; d <= last; d = addDays(d, 1)) out.push(d);
  return out;
}

// --- Time zones ---

const partFormats = new Map<string, Intl.DateTimeFormat>();

function wallParts(t: number, zone: string) {
  let f = partFormats.get(zone);
  if (!f) {
    f = new Intl.DateTimeFormat("en-US", {
      timeZone: zone,
      hourCycle: "h23",
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
    });
    partFormats.set(zone, f);
  }
  const p = { year: 0, month: 0, day: 0, hour: 0, minute: 0, second: 0 };
  for (const part of f.formatToParts(t)) {
    if (part.type in p) p[part.type as keyof typeof p] = Number(part.value);
  }
  if (p.hour === 24) p.hour = 0;
  return p;
}

export interface WallTime {
  day: string;
  /** Minutes since midnight. */
  minutes: number;
}

/** The date and time of day of the instant t in zone. */
export function wallTime(t: number, zone: string): WallTime {
  const p = wallParts(t, zone);
  return { day: `${pad(p.year, 4)}-${pad(p.month)}-${pad(p.day)}`, minutes: p.hour * 60 + p.minute };
}

/** The offset of zone from UTC at t, in minutes. */
export function offsetAt(t: number, zone: string): number {
  const p = wallParts(t, zone);
  const wall = Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute, p.second);
  return Math.round((wall - Math.floor(t / 1000) * 1000) / MINUTE);
}

/**
 * The instant of a wall time in zone. Times skipped when clocks go forward
 * move forward with them; repeated ones pick one of the two instants.
 */
export function fromWall(day: string, minutes: number, zone: string): number {
  const wall = dayMillis(day) + minutes * MINUTE;
  const first = wall - offsetAt(wall, zone) * MINUTE;
  const second = wall - offsetAt(first, zone) * MINUTE;
  if (second + offsetAt(second, zone) * MINUTE === wall) return second;
  return Math.max(first, second);
}

/** The instant a day starts in zone. */
export function dayStart(day: string, zone: string): number {
  return fromWall(day, 0, zone);
}

/** The day it is now in zone. */
export function today(zone: string): string {
  return wallTime(Date.now(), zone).day;
}

/** t as an RFC 3339 time in zone, such as 2030-12-25T00:00:00-08:00. */
export function isoInZone(t: number, zone: string): string {
  const p = wallParts(t, zone);
  const off = offsetAt(t, zone);
  const abs = Math.abs(off);
  const date = `${pad(p.year, 4)}-${pad(p.month)}-${pad(p.day)}`;
  return `${date}T${pad(p.hour)}:${pad(p.minute)}:${pad(p.second)}${off < 0 ? "-" : "+"}${pad(Math.floor(abs / 60))}:${pad(abs % 60)}`;
}

export function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC";
  } catch {
    return "UTC";
  }
}

export function isValidZone(zone: string): boolean {
  if (!zone) return false;
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: zone });
    return true;
  } catch {
    return false;
  }
}

let zoneNames: string[] | null = null;

/** The zones the browser knows, UTC first. */
export function allZones(): string[] {
  if (!zoneNames) {
    let list: string[] = [];
    try {
      list = Intl.supportedValuesOf("timeZone");
    } catch {
      list = [browserZone()];
    }
    zoneNames = ["UTC", ...list.filter((z) => z !== "UTC").sort()];
  }
  return zoneNames;
}

/** The offset of zone at t like "GMT-5" or "GMT+5:30". */
export function offsetName(t: number, zone: string): string {
  const off = offsetAt(t, zone);
  if (off === 0) return "GMT";
  const abs = Math.abs(off);
  return `GMT${off < 0 ? "-" : "+"}${Math.floor(abs / 60)}${abs % 60 ? ":" + pad(abs % 60) : ""}`;
}

const abbrFormats = new Map<string, Intl.DateTimeFormat>();

/** A short name of zone at t, such as "EST", or its offset if it has none. */
export function zoneAbbr(t: number, zone: string): string {
  let f = abbrFormats.get(zone);
  if (!f) {
    f = new Intl.DateTimeFormat("en-US", { timeZone: zone, timeZoneName: "short" });
    abbrFormats.set(zone, f);
  }
  return f.formatToParts(t).find((p) => p.type === "timeZoneName")?.value ?? offsetName(t, zone);
}

/** The place a zone is named after, such as "New York" for America/New_York. */
export function zoneCity(zone: string): string {
  if (zone === "UTC" || zone === "Etc/UTC") return "UTC";
  return zone.slice(zone.lastIndexOf("/") + 1).replaceAll("_", " ");
}

/** The label of a zone in pickers, such as "(GMT-5) America/New York". */
export function zoneOption(zone: string, t = Date.now()): string {
  return `(${offsetName(t, zone)}) ${zone.replaceAll("_", " ")}`;
}

// --- Formatting ---

const formats = new Map<string, Intl.DateTimeFormat>();

function format(zone: string, opts: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = zone + JSON.stringify(opts);
  let f = formats.get(key);
  if (!f) {
    f = new Intl.DateTimeFormat(undefined, { ...opts, timeZone: zone });
    formats.set(key, f);
  }
  return f;
}

/** A time of day such as "9:30 AM". */
export function formatTime(t: number, zone: string): string {
  return format(zone, { hour: "numeric", minute: "2-digit" }).format(t);
}

/** A time of day without minutes on the hour, such as "9 AM" or "9:30 AM". */
export function formatShortTime(t: number, zone: string): string {
  if (wallTime(t, zone).minutes % 60) return formatTime(t, zone);
  return format(zone, { hour: "numeric" }).format(t);
}

const dayStyles = {
  long: { weekday: "long", month: "long", day: "numeric", year: "numeric" },
  full: { weekday: "long", month: "long", day: "numeric" },
  medium: { weekday: "short", month: "short", day: "numeric" },
  monthDay: { month: "short", day: "numeric" },
  monthDayYear: { month: "short", day: "numeric", year: "numeric" },
  monthYear: { month: "long", year: "numeric" },
  monthShort: { month: "short" },
  weekday: { weekday: "short" },
  weekdayLong: { weekday: "long" },
  weekdayNarrow: { weekday: "narrow" },
} satisfies Record<string, Intl.DateTimeFormatOptions>;

export type DayStyle = keyof typeof dayStyles;

export function formatDay(day: string, style: DayStyle): string {
  return format("UTC", dayStyles[style]).format(dayDate(day));
}

/** A range of days such as "Dec 22 – 28, 2030". */
export function formatDayRange(first: string, last: string, style: DayStyle = "monthDayYear"): string {
  if (first === last) return formatDay(first, style);
  return format("UTC", dayStyles[style]).formatRange(dayDate(first), dayDate(last));
}

/**
 * When an event takes place, such as "Wednesday, December 25 · 9:00 – 10:00 AM",
 * with the year when it isn't this year.
 */
export function formatWhen(start: number, end: number, allDay: boolean, zone: string): string {
  const thisYear = wallTime(Date.now(), zone).day.slice(0, 4);
  const inThisYear = (...days: string[]) => days.every((d) => d.slice(0, 4) === thisYear);
  if (allDay) {
    const first = utcDay(start);
    let last = addDays(utcDay(end), -1);
    if (last < first) last = first;
    return formatDayRange(first, last, inThisYear(first, last) ? "full" : "long");
  }
  const a = wallTime(start, zone);
  const b = wallTime(end, zone);
  const sameYear = inThisYear(a.day, b.day);
  const day = formatDay(a.day, sameYear ? "full" : "long");
  if (a.day === b.day) {
    return `${day} · ${format(zone, { hour: "numeric", minute: "2-digit" }).formatRange(start, Math.max(start, end))}`;
  }
  if (b.minutes === 0 && addDays(a.day, 1) === b.day) {
    return `${day} · ${formatTime(start, zone)} – ${formatTime(end, zone)}`;
  }
  return format(zone, {
    weekday: "short",
    month: "short",
    day: "numeric",
    year: sameYear ? undefined : "numeric",
    hour: "numeric",
    minute: "2-digit",
  }).formatRange(start, end);
}

// --- Repeat rules ---

export const ruleDays = ["SU", "MO", "TU", "WE", "TH", "FR", "SA"] as const;
export type Freq = "DAILY" | "WEEKLY" | "MONTHLY" | "YEARLY";

/** The parts of a repeat rule the editor knows; others are kept in rest. */
export interface RepeatRule {
  freq: Freq;
  interval: number;
  /** Days such as "MO", or with a position in the month such as "4TH" or "-1FR". */
  byDay: string[];
  byMonthDay: number[];
  /** 0 for none. */
  count: number;
  /** The last day the event may take place, "" for none. */
  until: string;
  rest: string[];
}

/** Parses a repeat rule; zone turns an UNTIL time into a day. */
export function parseRule(s: string, zone: string): RepeatRule | null {
  s = s.trim().replace(/^RRULE:/i, "");
  if (!s) return null;
  const r: RepeatRule = { freq: "DAILY", interval: 1, byDay: [], byMonthDay: [], count: 0, until: "", rest: [] };
  let freq = "";
  for (const part of s.split(";")) {
    const [key, value = ""] = part.split("=");
    switch (key.toUpperCase()) {
      case "FREQ":
        freq = value.toUpperCase();
        break;
      case "INTERVAL":
        r.interval = Math.max(1, Number(value) || 1);
        break;
      case "BYDAY":
        r.byDay = value.toUpperCase().split(",").filter(Boolean);
        break;
      case "BYMONTHDAY":
        r.byMonthDay = value
          .split(",")
          .map(Number)
          .filter((n) => Number.isInteger(n) && n !== 0);
        break;
      case "COUNT":
        r.count = Math.max(0, Number(value) || 0);
        break;
      case "UNTIL": {
        const m = /^(\d{4})(\d{2})(\d{2})(?:T(\d{2})(\d{2})(\d{2})(Z?))?$/.exec(value);
        if (!m) break;
        const day = `${m[1]}-${m[2]}-${m[3]}`;
        r.until = m[4] && m[7] ? wallTime(Date.UTC(+m[1], +m[2] - 1, +m[3], +m[4], +m[5], +m[6]), zone).day : day;
        break;
      }
      default:
        if (part) r.rest.push(part);
    }
  }
  if (freq !== "DAILY" && freq !== "WEEKLY" && freq !== "MONTHLY" && freq !== "YEARLY") return null;
  r.freq = freq;
  return r;
}

export function buildRule(r: RepeatRule): string {
  const parts = [`FREQ=${r.freq}`];
  if (r.interval > 1) parts.push(`INTERVAL=${r.interval}`);
  if (r.byDay.length) parts.push(`BYDAY=${r.byDay.join(",")}`);
  if (r.byMonthDay.length) parts.push(`BYMONTHDAY=${r.byMonthDay.join(",")}`);
  parts.push(...r.rest);
  if (r.count > 0) parts.push(`COUNT=${r.count}`);
  else if (r.until) parts.push(`UNTIL=${r.until.replaceAll("-", "")}`);
  return parts.join(";");
}

/** Which of its weekdays in the month day is: 1 to 4, or -1 for the fifth, which is the last. */
export function weekOfMonth(day: string): number {
  const nth = Math.ceil(Number(day.slice(8)) / 7);
  return nth === 5 ? -1 : nth;
}

/** Whether day is the last of its weekdays in the month. */
export function lastOfMonth(day: string): boolean {
  return Number(day.slice(8)) + 7 > daysInMonth(day);
}

const ordinals = ["first", "second", "third", "fourth", "fifth"];

export function ordinal(n: number): string {
  return n === -1 ? "last" : (ordinals[n - 1] ?? `${n}th`);
}

/** The rules of the repeat menu, for an event starting on day. */
export function repeatPresets(day: string): { label: string; rule: string }[] {
  const wd = weekday(day);
  const name = formatDay(day, "weekdayLong");
  const nth = weekOfMonth(day);
  return [
    { label: "Does not repeat", rule: "" },
    { label: "Daily", rule: "FREQ=DAILY" },
    { label: `Weekly on ${name}`, rule: `FREQ=WEEKLY;BYDAY=${ruleDays[wd]}` },
    { label: `Monthly on the ${ordinal(nth)} ${name}`, rule: `FREQ=MONTHLY;BYDAY=${nth}${ruleDays[wd]}` },
    { label: `Annually on ${formatDay(day, "monthDay")}`, rule: "FREQ=YEARLY" },
    { label: "Every weekday (Monday to Friday)", rule: "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR" },
  ];
}
