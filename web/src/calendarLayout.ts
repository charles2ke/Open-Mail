import { addDays, addMonths, DAY, daysFrom, diffDays, startOfMonth, startOfWeek, utcDay, wallTime } from "./calendarTime";
import type { CalendarEvent, CalendarViewName } from "./types";

/** How many days the schedule view lists. */
export const scheduleDays = 28;

/** The days a view shows around date. */
export function visibleDays(view: CalendarViewName, date: string, weekStart: number): string[] {
  switch (view) {
    case "day":
      return [date];
    case "week": {
      const first = startOfWeek(date, weekStart);
      return daysFrom(first, addDays(first, 6));
    }
    case "month": {
      const month = startOfMonth(date);
      const first = startOfWeek(month, weekStart);
      const end = addDays(addMonths(month, 1), -1);
      const weeks = Math.ceil((diffDays(end, first) + 1) / 7);
      return daysFrom(first, addDays(first, weeks * 7 - 1));
    }
    case "schedule":
      return daysFrom(date, addDays(date, scheduleDays - 1));
  }
}

/** The date n periods of a view after date. */
export function stepDate(view: CalendarViewName, date: string, n: number): string {
  switch (view) {
    case "day":
      return addDays(date, n);
    case "week":
      return addDays(date, 7 * n);
    case "month":
      return addMonths(date, n);
    case "schedule":
      return addDays(date, scheduleDays * n);
  }
}

/** The first and last days an event takes place on in zone. */
export function eventDays(ev: CalendarEvent, zone: string): { first: string; last: string } {
  const start = Date.parse(ev.start);
  const end = Date.parse(ev.end);
  if (ev.all_day) {
    const first = utcDay(start);
    const last = addDays(utcDay(end), -1);
    return { first, last: last < first ? first : last };
  }
  const a = wallTime(start, zone);
  if (end <= start) return { first: a.day, last: a.day };
  const b = wallTime(end, zone);
  const last = b.minutes === 0 ? addDays(b.day, -1) : b.day;
  return { first: a.day, last: last < a.day ? a.day : last };
}

/** Whether an event goes in the all-day row of the day and week views rather than the time grid. */
export function inAllDayRow(ev: CalendarEvent): boolean {
  return ev.all_day || Date.parse(ev.end) - Date.parse(ev.start) >= DAY;
}

/** An event drawn as a bar across days. */
export interface Bar {
  ev: CalendarEvent;
  /** Index of the first day of the bar in the row. */
  first: number;
  span: number;
  lane: number;
  /** The event started before, or goes on after, the row. */
  startsBefore: boolean;
  endsAfter: boolean;
}

/**
 * Lays out events as bars over the days of a row, such as a week, putting
 * each in the lowest lane free on all its days. Longer events go first.
 */
export function layoutBars(events: CalendarEvent[], days: string[], zone: string): Bar[] {
  const rowFirst = days[0];
  const rowLast = days[days.length - 1];
  const items = events
    .map((ev) => ({ ev, ...eventDays(ev, zone) }))
    .filter((i) => i.first <= rowLast && i.last >= rowFirst)
    .map((i) => ({
      ...i,
      a: Math.max(0, diffDays(i.first, rowFirst)),
      b: Math.min(days.length - 1, diffDays(i.last, rowFirst)),
    }));
  items.sort(
    (x, y) =>
      x.a - y.a ||
      y.b - y.a - (x.b - x.a) ||
      Number(y.ev.all_day) - Number(x.ev.all_day) ||
      Date.parse(x.ev.start) - Date.parse(y.ev.start) ||
      x.ev.title.localeCompare(y.ev.title),
  );
  const lanes: boolean[][] = [];
  return items.map((i) => {
    let lane = 0;
    for (; ; lane++) {
      const used = (lanes[lane] ??= []);
      let free = true;
      for (let d = i.a; d <= i.b && free; d++) free = !used[d];
      if (free) {
        for (let d = i.a; d <= i.b; d++) used[d] = true;
        break;
      }
    }
    return { ev: i.ev, first: i.a, span: i.b - i.a + 1, lane, startsBefore: i.first < rowFirst, endsAfter: i.last > rowLast };
  });
}

/** A piece of a bar that is shown, and how many bars each day hides. */
export interface RowFit {
  pieces: (Bar & { cut: boolean })[];
  /** For each day, the number of bars not shown. */
  more: number[];
  /** For each day, the lane the "more" link goes in. */
  moreLane: number[];
}

/**
 * Fits bars into fit lanes. Days with more bars than lanes show one lane
 * less and a link for the rest; bars are cut where they cross such days.
 */
export function fitBars(bars: Bar[], days: number, fit: number): RowFit {
  fit = Math.max(1, fit);
  const top = new Array<number>(days).fill(-1);
  for (const b of bars) for (let d = b.first; d < b.first + b.span; d++) top[d] = Math.max(top[d], b.lane);
  const limit = top.map((t) => (t < fit ? fit : fit - 1));
  const more = new Array<number>(days).fill(0);
  const pieces: RowFit["pieces"] = [];
  for (const b of bars) {
    let start = -1;
    const end = b.first + b.span;
    for (let d = b.first; d <= end; d++) {
      const shown = d < end && b.lane < limit[d];
      if (d < end && !shown) more[d]++;
      if (shown && start < 0) start = d;
      if (!shown && start >= 0) {
        pieces.push({
          ...b,
          first: start,
          span: d - start,
          startsBefore: b.startsBefore || start > b.first,
          endsAfter: b.endsAfter || d < end,
          cut: start > b.first || d < end,
        });
        start = -1;
      }
    }
  }
  return { pieces, more, moreLane: limit };
}

/** A timed event placed in the column of a day. */
export interface Placed {
  ev: CalendarEvent;
  /** Minutes since midnight. */
  top: number;
  bottom: number;
  /** Column, number of columns and columns taken in its group of overlapping events. */
  col: number;
  cols: number;
  span: number;
  startsBefore: boolean;
  endsAfter: boolean;
}

/**
 * Places the timed events of day in zone side by side where they overlap.
 * Events take at least minMinutes of height, so short ones stay readable.
 */
export function layoutDay(events: CalendarEvent[], day: string, zone: string, minMinutes = 20): Placed[] {
  const next = addDays(day, 1);
  const segs: Omit<Placed, "col" | "cols" | "span">[] = [];
  for (const ev of events) {
    const start = Date.parse(ev.start);
    const end = Date.parse(ev.end);
    const a = wallTime(start, zone);
    const b = end > start ? wallTime(end, zone) : a;
    if (a.day > day || b.day < day) continue;
    if (b.day === day && b.minutes === 0 && a.day < day) continue;
    const top = a.day < day ? 0 : a.minutes;
    const bottom = b.day > day ? 1440 : b.minutes;
    segs.push({
      ev,
      top,
      bottom: Math.max(top, bottom),
      startsBefore: a.day < day,
      endsAfter: b.day > next || (b.day === next && b.minutes > 0),
    });
  }
  segs.sort((x, y) => x.top - y.top || y.bottom - y.top - (x.bottom - x.top) || x.ev.title.localeCompare(y.ev.title));

  const out: Placed[] = [];
  type Item = (typeof segs)[number] & { col: number; vb: number };
  let group: Item[] = [];
  let groupEnd = -1;
  const columns: number[] = [];
  const flush = () => {
    const n = columns.length;
    for (const s of group) {
      let span = 1;
      for (let c = s.col + 1; c < n; c++) {
        if (group.some((o) => o.col === c && o.top < s.vb && s.top < o.vb)) break;
        span++;
      }
      out.push({ ev: s.ev, top: s.top, bottom: s.bottom, startsBefore: s.startsBefore, endsAfter: s.endsAfter, col: s.col, cols: n, span });
    }
    group = [];
    groupEnd = -1;
    columns.length = 0;
  };
  for (const s of segs) {
    if (group.length && s.top >= groupEnd) flush();
    const vb = Math.max(s.bottom, s.top + minMinutes);
    let col = columns.findIndex((bottom) => bottom <= s.top);
    if (col < 0) {
      col = columns.length;
      columns.push(vb);
    } else {
      columns[col] = vb;
    }
    group.push({ ...s, col, vb });
    groupEnd = Math.max(groupEnd, vb);
  }
  flush();
  return out;
}

/** A readable text color on an event color. */
export function textOn(color: string): string {
  const m = /^#([0-9a-f]{6})$/i.exec(color);
  if (!m) return "#fff";
  const n = parseInt(m[1], 16);
  const linear = (channel: number) => {
    const value = channel / 255;
    return value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4;
  };
  const lum = 0.2126 * linear((n >> 16) & 255) + 0.7152 * linear((n >> 8) & 255) + 0.0722 * linear(n & 255);
  const darkLum = linear(31);
  const darkContrast = (lum + 0.05) / (darkLum + 0.05);
  const lightContrast = 1.05 / (lum + 0.05);
  return darkContrast >= lightContrast ? "#1f1f1f" : "#fff";
}

/** A key that tells occurrences apart, even of recurring events and holidays. */
export function eventKey(ev: CalendarEvent): string {
  return `${ev.calendar_id}-${ev.id}-${ev.uid}-${ev.instance ?? ev.start}`;
}
