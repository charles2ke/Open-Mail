import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type MouseEvent } from "react";
import { CalendarDays, Lock, Plane } from "lucide-react";
import { calendarName, useCalendar } from "../calendarContext";
import { eventDays, eventKey, fitBars, inAllDayRow, layoutBars, layoutDay, textOn, type Placed } from "../calendarLayout";
import { addDays, formatDay, formatDayRange, formatShortTime, formatWhen, fromWall, MINUTE, wallTime, zoneAbbr } from "../calendarTime";
import { navigate } from "../router";
import type { CalendarEvent } from "../types";
import { calendarHref } from "../views";
import { EmptyState } from "./common";

const hourPx = 48;

/** The current time, updated every minute. */
export function useNow(): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    let timer = 0;
    const schedule = () => {
      timer = window.setTimeout(
        () => {
          setNow(Date.now());
          schedule();
        },
        MINUTE - (Date.now() % MINUTE) + 50,
      );
    };
    schedule();
    return () => window.clearTimeout(timer);
  }, []);
  return now;
}

export function eventTitle(ev: CalendarEvent): string {
  return ev.title || "(No title)";
}

/** The user's answer to an invitation, or undefined for their own events. */
export function myAnswer(ev: CalendarEvent) {
  return ev.invited_as ? ev.my_status : undefined;
}

function eventClass(ev: CalendarEvent, kind: string): string {
  let c = "ev " + kind;
  const answer = myAnswer(ev);
  if (ev.status === "cancelled" || answer === "declined") c += " declined";
  else if (answer === "needs-action") c += " pending";
  else if (answer === "tentative" || ev.status === "tentative") c += " tentative";
  return c;
}

export function evStyle(color: string, extra?: CSSProperties): CSSProperties {
  return { "--ev": color, "--ev-fg": textOn(color), ...extra } as CSSProperties;
}

/** What screen readers announce for an event. */
function describe(ev: CalendarEvent, zone: string, calendar: string): string {
  const parts = [eventTitle(ev), formatWhen(Date.parse(ev.start), Date.parse(ev.end), ev.all_day, zone)];
  if (ev.location) parts.push(ev.location);
  if (calendar) parts.push(calendar);
  const answer = myAnswer(ev);
  if (ev.status === "cancelled") parts.push("Cancelled");
  else if (answer === "needs-action") parts.push("Not answered yet");
  else if (answer === "declined") parts.push("Declined");
  else if (answer === "tentative") parts.push("Maybe");
  return parts.join(", ");
}

function EventIcon({ ev }: { ev: CalendarEvent }) {
  if (ev.kind === "out_of_office") return <Plane size={12} className="ev-icon" />;
  if (ev.private) return <Lock size={12} className="ev-icon" />;
  return null;
}

/** Colors, labels and opening of events, shared by the views. */
function useEventHelpers() {
  const cal = useCalendar();
  return {
    zone: cal.zone,
    color: (ev: CalendarEvent) => cal.byId.get(ev.calendar_id)?.color ?? "#1a73e8",
    label: (ev: CalendarEvent) => {
      const c = cal.byId.get(ev.calendar_id);
      return describe(ev, cal.zone, c ? calendarName(c) : "");
    },
    open: (e: MouseEvent, ev: CalendarEvent) => {
      e.stopPropagation();
      cal.showEvent(ev);
    },
  };
}

/** Which of n equal columns of an element a click is in. */
function columnAt(e: MouseEvent<HTMLElement>, n: number): number {
  const r = e.currentTarget.getBoundingClientRect();
  return Math.min(n - 1, Math.max(0, Math.floor(((e.clientX - r.left) / r.width) * n)));
}

// --- Day and week ---

export function TimeGrid({ days, events, now }: { days: string[]; events: CalendarEvent[]; now: number }) {
  const cal = useCalendar();
  const h = useEventHelpers();
  const { zone } = cal;
  const wall = wallTime(now, zone);
  const scrollRef = useRef<HTMLDivElement>(null);

  const zones = useMemo(
    () => [...(cal.settings.extra_zones ?? []).filter((z) => z.zone !== zone), { zone, label: "" }],
    [cal.settings.extra_zones, zone],
  );
  const { bars, lanes, columns } = useMemo(() => {
    const bars = layoutBars(events.filter(inAllDayRow), days, zone);
    const timed = events.filter((e) => !inAllDayRow(e));
    return {
      bars,
      lanes: bars.reduce((n, b) => Math.max(n, b.lane + 1), 0),
      columns: days.map((d) => layoutDay(timed, d, zone)),
    };
  }, [events, days, zone]);
  // Hours are labeled as on the first day; the other zones show the same instants.
  const gutters = useMemo(() => {
    const noon = fromWall(days[0], 12 * 60, zone);
    return zones.map((z) => ({
      ...z,
      name: z.label || zoneAbbr(noon, z.zone),
      hours: Array.from({ length: 23 }, (_, i) => formatShortTime(fromWall(days[0], (i + 1) * 60, zone), z.zone)),
    }));
  }, [zones, days, zone]);

  // Scrolls to the morning, or to now when today is shown, when the days change.
  const shown = days.join();
  const showsToday = days.includes(wall.day);
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    el.scrollTop = showsToday ? (wall.minutes / 60) * hourPx - el.clientHeight / 3 : 7 * hourPx - 8;
    // Only when other days are shown, not every minute.
  }, [shown]);

  const createAt = (e: MouseEvent<HTMLDivElement>, day: string) => {
    if (e.target !== e.currentTarget) return;
    const y = e.clientY - e.currentTarget.getBoundingClientRect().top;
    const minutes = Math.max(0, Math.min(23 * 60 + 30, Math.floor((y / hourPx) * 2) * 30));
    cal.newEvent({ start: fromWall(day, minutes, zone) });
  };

  const cols = { gridTemplateColumns: `repeat(${days.length}, minmax(0, 1fr))` };
  return (
    <div className={"cal-tgrid" + (days.length === 1 ? " one-day" : "")}>
      <div className="cal-thead">
        <div className="cal-zones">
          {gutters.map((g) => (
            <div key={g.zone} className="cal-zone-name" title={g.zone.replaceAll("_", " ")}>
              {g.name}
            </div>
          ))}
        </div>
        <div className="cal-thead-days">
          <div className="cal-dayheads" style={cols}>
            {days.map((d) => (
              <div key={d} className={"cal-dayhead" + (d === wall.day ? " today" : "") + (d < wall.day ? " past" : "")}>
                <span className="cal-dow">{formatDay(d, "weekday")}</span>
                <button className="cal-daynum" title={formatDay(d, "long")} onClick={() => navigate(calendarHref("day", d))}>
                  {Number(d.slice(8))}
                </button>
              </div>
            ))}
          </div>
          <div
            className="cal-allday"
            style={{ ...cols, gridTemplateRows: `repeat(${Math.max(1, lanes)}, 24px)` }}
            title="Create an all-day event"
            onClick={(e) => {
              if (e.target === e.currentTarget) cal.newEvent({ allDay: true, day: days[columnAt(e, days.length)] });
            }}
          >
            {bars.map((b) => (
              <button
                key={eventKey(b.ev)}
                type="button"
                className={eventClass(b.ev, "ev-bar") + (b.startsBefore ? " cont-start" : "") + (b.endsAfter ? " cont-end" : "")}
                style={evStyle(h.color(b.ev), { gridColumn: `${b.first + 1} / span ${b.span}`, gridRow: b.lane + 1 })}
                aria-label={h.label(b.ev)}
                title={h.label(b.ev)}
                onClick={(e) => h.open(e, b.ev)}
              >
                {!b.ev.all_day && !b.startsBefore && <span className="ev-time">{formatShortTime(Date.parse(b.ev.start), zone)}</span>}
                <EventIcon ev={b.ev} />
                <span className="ev-title">{eventTitle(b.ev)}</span>
              </button>
            ))}
          </div>
        </div>
      </div>
      <div className="cal-tbody" ref={scrollRef}>
        <div className="cal-zones">
          {gutters.map((g) => (
            <div key={g.zone} className="cal-gutter" aria-hidden="true">
              {g.hours.map((label, i) => (
                <span key={i} style={{ top: (i + 1) * hourPx }}>
                  {label}
                </span>
              ))}
            </div>
          ))}
        </div>
        <div className="cal-cols" style={{ ...cols, height: 24 * hourPx }}>
          {days.map((d, i) => (
            <div key={d} className={"cal-col" + (d === wall.day ? " today" : "")} onClick={(e) => createAt(e, d)}>
              {columns[i].map((p) => (
                <TimedEvent key={eventKey(p.ev)} p={p} zone={zone} color={h.color(p.ev)} label={h.label(p.ev)} onOpen={h.open} />
              ))}
              {d === wall.day && <div className="cal-now" style={{ top: (wall.minutes / 60) * hourPx }} aria-hidden="true" />}
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}

function TimedEvent(props: {
  p: Placed;
  zone: string;
  color: string;
  label: string;
  onOpen: (e: MouseEvent, ev: CalendarEvent) => void;
}) {
  const { p, zone } = props;
  const ev = p.ev;
  const minutes = Math.max(p.bottom - p.top, 20);
  const short = minutes < 45;
  const start = Date.parse(ev.start);
  const end = Date.parse(ev.end);
  const time = `${formatShortTime(start, zone)} – ${formatShortTime(end, zone)}`;
  return (
    <button
      type="button"
      className={eventClass(ev, "ev-timed") + (short ? " short" : "") + (p.col > 0 ? " stacked" : "")}
      style={evStyle(props.color, {
        top: (p.top / 60) * hourPx,
        height: (minutes / 60) * hourPx - 2,
        left: `${(p.col / p.cols) * 100}%`,
        width: `calc(${(p.span / p.cols) * 100}% - 6px)`,
      })}
      aria-label={props.label}
      title={props.label}
      onClick={(e) => props.onOpen(e, ev)}
    >
      {short ? (
        <span className="ev-line">
          <EventIcon ev={ev} />
          <span className="ev-title">{eventTitle(ev)}</span>
          <span className="ev-time">, {formatShortTime(start, zone)}</span>
        </span>
      ) : (
        <>
          <span className="ev-title">
            <EventIcon ev={ev} />
            {eventTitle(ev)}
          </span>
          <span className="ev-time">{time}</span>
          {ev.location && minutes >= 75 && <span className="ev-loc">{ev.location}</span>}
        </>
      )}
    </button>
  );
}

// --- Month ---

export function MonthView({ days, month, events, now }: { days: string[]; month: string; events: CalendarEvent[]; now: number }) {
  const { zone } = useCalendar();
  const todayDay = wallTime(now, zone).day;
  const weeks = useMemo(() => {
    const out: string[][] = [];
    for (let i = 0; i < days.length; i += 7) out.push(days.slice(i, i + 7));
    return out;
  }, [days]);
  const bodyRef = useRef<HTMLDivElement>(null);
  const [fit, setFit] = useState(3);
  useLayoutEffect(() => {
    const el = bodyRef.current;
    if (!el) return;
    const measure = () => setFit(Math.max(1, Math.floor((el.clientHeight / weeks.length - 30) / 22)));
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [weeks.length]);

  return (
    <div className="cal-month">
      <div className="cal-month-head" aria-hidden="true">
        {weeks[0].map((d) => (
          <div key={d}>{formatDay(d, "weekday")}</div>
        ))}
      </div>
      <div className="cal-month-body" ref={bodyRef}>
        {weeks.map((w) => (
          <MonthWeek key={w[0]} days={w} events={events} fit={fit} month={month.slice(0, 7)} todayDay={todayDay} />
        ))}
      </div>
    </div>
  );
}

function MonthWeek(props: { days: string[]; events: CalendarEvent[]; fit: number; month: string; todayDay: string }) {
  const cal = useCalendar();
  const h = useEventHelpers();
  const { days, fit } = props;
  const { zone } = cal;
  const row = useMemo(() => fitBars(layoutBars(props.events, days, zone), days.length, fit), [props.events, days, zone, fit]);
  return (
    <div className="cal-week">
      <div className="cal-week-cells">
        {days.map((d) => (
          <div key={d} className={"cal-mcell" + (d.slice(0, 7) !== props.month ? " other" : "") + (d < props.todayDay ? " past" : "")}>
            <button
              className={"cal-mnum" + (d === props.todayDay ? " today" : "")}
              title={formatDay(d, "long")}
              onClick={() => navigate(calendarHref("day", d))}
            >
              {d.endsWith("-01") ? formatDay(d, "monthDay") : Number(d.slice(8))}
            </button>
          </div>
        ))}
      </div>
      <div
        className="cal-week-events"
        style={{ gridTemplateRows: `repeat(${fit}, 22px)` }}
        onClick={(e) => {
          if (e.target === e.currentTarget) cal.newEvent({ allDay: true, day: days[columnAt(e, days.length)] });
        }}
      >
        {row.pieces.map((p) => {
          const ev = p.ev;
          const place = { gridColumn: `${p.first + 1} / span ${p.span}`, gridRow: p.lane + 1 };
          const start = Date.parse(ev.start);
          if (!inAllDayRow(ev) && p.span === 1 && !p.startsBefore && !p.endsAfter) {
            return (
              <button
                key={eventKey(ev) + p.first}
                type="button"
                className={eventClass(ev, "ev-dot")}
                style={evStyle(h.color(ev), place)}
                aria-label={h.label(ev)}
                title={h.label(ev)}
                onClick={(e) => h.open(e, ev)}
              >
                <span className="ev-mark" />
                <span className="ev-time">{formatShortTime(start, zone)}</span>
                <EventIcon ev={ev} />
                <span className="ev-title">{eventTitle(ev)}</span>
              </button>
            );
          }
          return (
            <button
              key={eventKey(ev) + p.first}
              type="button"
              className={eventClass(ev, "ev-bar") + (p.startsBefore ? " cont-start" : "") + (p.endsAfter ? " cont-end" : "")}
              style={evStyle(h.color(ev), place)}
              aria-label={h.label(ev)}
              title={h.label(ev)}
              onClick={(e) => h.open(e, ev)}
            >
              {!ev.all_day && !p.startsBefore && <span className="ev-time">{formatShortTime(start, zone)}</span>}
              <EventIcon ev={ev} />
              <span className="ev-title">{eventTitle(ev)}</span>
            </button>
          );
        })}
        {row.more.map(
          (n, i) =>
            n > 0 && (
              <button
                key={"more-" + i}
                type="button"
                className="cal-more"
                style={{ gridColumn: i + 1, gridRow: row.moreLane[i] + 1 }}
                title={`Show all events on ${formatDay(days[i], "long")}`}
                onClick={() => navigate(calendarHref("day", days[i]))}
              >
                {n} more
              </button>
            ),
        )}
      </div>
    </div>
  );
}

// --- Schedule ---

/** The time of an event on one of its days in the schedule. */
function scheduleTime(ev: CalendarEvent, day: string, zone: string): string {
  if (ev.all_day) return "All day";
  const start = Date.parse(ev.start);
  const end = Date.parse(ev.end);
  const a = wallTime(start, zone);
  const b = wallTime(end, zone);
  const startsToday = a.day === day;
  const endsToday = b.day === day || (b.day === addDays(day, 1) && b.minutes === 0);
  if (startsToday && endsToday) return `${formatShortTime(start, zone)} – ${formatShortTime(end, zone)}`;
  if (startsToday) return `From ${formatShortTime(start, zone)}`;
  if (endsToday) return `Until ${formatShortTime(end, zone)}`;
  return "All day";
}

export function ScheduleView({ days, events, now }: { days: string[]; events: CalendarEvent[]; now: number }) {
  const cal = useCalendar();
  const h = useEventHelpers();
  const { zone } = cal;
  const todayDay = wallTime(now, zone).day;
  const groups = useMemo(() => {
    const spans = events.map((ev) => ({ ev, ...eventDays(ev, zone) }));
    return days
      .map((day) => ({ day, items: spans.filter((s) => s.first <= day && s.last >= day).map((s) => s.ev) }))
      .filter((g) => g.items.length > 0);
  }, [events, days, zone]);

  if (groups.length === 0) {
    return (
      <EmptyState icon={<CalendarDays size={48} />} title="Nothing planned">
        <p>There are no events from {formatDayRange(days[0], days[days.length - 1])}.</p>
        <button className="btn" onClick={() => cal.newEvent({ day: days[0] })}>
          Create event
        </button>
      </EmptyState>
    );
  }
  return (
    <div className="cal-schedule">
      {groups.map((g) => (
        <section key={g.day} className={"sch-day" + (g.day === todayDay ? " today" : "")} aria-label={formatDay(g.day, "long")}>
          <div className="sch-date">
            <button className="cal-daynum" title={formatDay(g.day, "long")} onClick={() => navigate(calendarHref("day", g.day))}>
              {Number(g.day.slice(8))}
            </button>
            <span className="sch-dow">
              {formatDay(g.day, "monthShort")}, {formatDay(g.day, "weekday")}
            </span>
          </div>
          <ul className="sch-events">
            {g.items.map((ev) => (
              <li key={eventKey(ev)}>
                <button
                  type="button"
                  className={eventClass(ev, "sch-ev")}
                  style={evStyle(h.color(ev))}
                  aria-label={h.label(ev)}
                  onClick={(e) => h.open(e, ev)}
                >
                  <span className="ev-mark" />
                  <span className="sch-time">{scheduleTime(ev, g.day, zone)}</span>
                  <span className="sch-title">
                    <EventIcon ev={ev} />
                    <span className="ev-title">{eventTitle(ev)}</span>
                    {ev.location && <span className="sch-loc">{ev.location}</span>}
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}
