import { useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type FormEvent, type ReactNode } from "react";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { CalendarX2, ChevronDown, ChevronLeft, ChevronRight, EllipsisVertical, Plus, Settings as SettingsIcon } from "lucide-react";
import { api } from "../api";
import {
  CalendarContext,
  calendarColors,
  calendarName,
  calendarSettingsOf,
  useCalendar,
  type CalendarDialog,
  type CalendarUI,
  type NewEventInit,
  type NotifyQuestion,
} from "../calendarContext";
import { stepDate, visibleDays } from "../calendarLayout";
import {
  addDays,
  addMonths,
  browserZone,
  dayStart,
  diffDays,
  formatDay,
  formatDayRange,
  formatTime,
  isoInZone,
  isValidZone,
  startOfMonth,
  startOfWeek,
  wallTime,
  zoneAbbr,
  zoneCity,
} from "../calendarTime";
import { useHotkeys, useMediaQuery } from "../hooks";
import { keys, useCalendars } from "../queries";
import { Link, navigate, useLocation } from "../router";
import { useSession } from "../session";
import type { Calendar, CalendarEvent, CalendarViewName, EventScope } from "../types";
import { calendarHref, type CalendarRoute } from "../views";
import { CalendarDialogs } from "./CalendarDialogs";
import { MonthView, ScheduleView, TimeGrid, useNow } from "./CalendarViews";
import { EmptyState } from "./common";
import { Modal, useDialogs } from "./Dialog";
import { EventDetails } from "./EventDetails";
import { EventEditor } from "./EventEditor";
import { Menu, MenuList, Popover } from "./Menu";
import { useToast } from "./Toasts";

type Question =
  | { kind: "scope"; title: string; options: EventScope[]; resolve: (s: EventScope | null) => void }
  | { kind: "notify"; q: NotifyQuestion; resolve: (send: boolean | null) => void };

function readHidden(key: string): number[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(key) ?? "[]");
    return Array.isArray(v) ? v.filter((x): x is number => typeof x === "number") : [];
  } catch {
    return [];
  }
}

/** Holds the calendar's settings and the event, calendar and question dialogs. */
export function CalendarProvider({ children }: { children: ReactNode }) {
  const { user, settings: all } = useSession();
  const loc = useLocation();
  const settings = useMemo(() => calendarSettingsOf(all), [all]);
  const zone = isValidZone(settings.time_zone) ? settings.time_zone : browserZone();
  const [editor, setEditor] = useState<{ event?: CalendarEvent; init?: NewEventInit } | null>(null);
  const [details, setDetails] = useState<CalendarEvent | null>(null);
  const [dialog, setDialog] = useState<CalendarDialog | null>(null);
  const [question, setQuestion] = useState<Question | null>(null);
  // Calendars load once the calendar is used, not with every mail page.
  const { calendars } = useCalendars(loc.segments[0] === "calendar" || !!editor || !!details || !!dialog);
  const byId = useMemo(() => new Map(calendars.map((c) => [c.id, c])), [calendars]);

  const hiddenKey = `calendar-hidden-${user.id}`;
  const [hiddenList, setHiddenList] = useState(() => readHidden(hiddenKey));
  useEffect(() => {
    try {
      localStorage.setItem(hiddenKey, JSON.stringify(hiddenList));
    } catch {
      // Storage may be unavailable (private mode); keep the in-memory value.
    }
  }, [hiddenKey, hiddenList]);
  const hidden = useMemo(() => new Set(hiddenList), [hiddenList]);

  const askScope = useCallback(
    (title: string, options: EventScope[]) =>
      new Promise<EventScope | null>((resolve) => setQuestion({ kind: "scope", title, options, resolve })),
    [],
  );
  const askNotify = useCallback(
    (q: NotifyQuestion) => new Promise<boolean | null>((resolve) => setQuestion({ kind: "notify", q, resolve })),
    [],
  );

  const ui = useMemo<CalendarUI>(
    () => ({
      zone,
      settings,
      calendars,
      byId,
      hidden,
      setHidden: (id, h) => setHiddenList((list) => (h ? [...list.filter((x) => x !== id), id] : list.filter((x) => x !== id))),
      showOnly: (id) => setHiddenList(calendars.filter((c) => c.id !== id).map((c) => c.id)),
      newEvent: (init = {}) => {
        setDetails(null);
        setEditor({ init });
      },
      editEvent: (event) => {
        setDetails(null);
        setEditor({ event });
      },
      showEvent: setDetails,
      open: setDialog,
      askScope,
      askNotify,
    }),
    [zone, settings, calendars, byId, hidden, askScope, askNotify],
  );

  return (
    <CalendarContext.Provider value={ui}>
      {children}
      {details && <EventDetails event={details} onChange={setDetails} onClose={() => setDetails(null)} />}
      {editor && <EventEditor event={editor.event} init={editor.init} onClose={() => setEditor(null)} />}
      {dialog && <CalendarDialogs dialog={dialog} onClose={() => setDialog(null)} />}
      {question?.kind === "scope" && (
        <ScopeQuestion
          {...question}
          onDone={(s) => {
            question.resolve(s);
            setQuestion(null);
          }}
        />
      )}
      {question?.kind === "notify" && (
        <NotifyModal
          q={question.q}
          onDone={(send) => {
            question.resolve(send);
            setQuestion(null);
          }}
        />
      )}
    </CalendarContext.Provider>
  );
}

const scopeLabels: Record<EventScope, string> = {
  this: "This event",
  following: "This and following events",
  all: "All events",
};

function ScopeQuestion(props: { title: string; options: EventScope[]; onDone: (s: EventScope | null) => void }) {
  const [choice, setChoice] = useState(props.options[0]);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    props.onDone(choice);
  };
  return (
    <Modal
      title={props.title}
      onClose={() => props.onDone(null)}
      footer={
        <>
          <button className="btn" type="button" onClick={() => props.onDone(null)}>
            Cancel
          </button>
          <button className="btn primary" type="submit" form="scope-form">
            OK
          </button>
        </>
      }
    >
      <form id="scope-form" className="radios" role="radiogroup" aria-label={props.title} onSubmit={submit}>
        {props.options.map((o) => (
          <label key={o} className="check">
            <input type="radio" name="scope" checked={choice === o} onChange={() => setChoice(o)} />
            <span>{scopeLabels[o]}</span>
          </label>
        ))}
      </form>
    </Modal>
  );
}

function NotifyModal({ q, onDone }: { q: NotifyQuestion; onDone: (send: boolean | null) => void }) {
  return (
    <Modal
      title={q.title}
      onClose={() => onDone(null)}
      footer={
        <>
          <button className="btn" onClick={() => onDone(null)}>
            Back
          </button>
          <span className="spacer" />
          <button className="btn" onClick={() => onDone(false)}>
            {q.dontSend}
          </button>
          <button className="btn primary" onClick={() => onDone(true)}>
            {q.send}
          </button>
        </>
      }
    >
      <p className="dialog-message">{q.message}</p>
    </Modal>
  );
}

// --- Page ---

const viewNames: Record<CalendarViewName, { label: string; key: string; unit: string }> = {
  day: { label: "Day", key: "D", unit: "day" },
  week: { label: "Week", key: "W", unit: "week" },
  month: { label: "Month", key: "M", unit: "month" },
  schedule: { label: "Schedule", key: "A", unit: "period" },
};

/** The view a calendar route shows; phones show days instead of weeks. */
export function useCalendarView(route: CalendarRoute): CalendarViewName {
  const { settings } = useCalendar();
  const narrow = useMediaQuery("(max-width: 600px)");
  if (route.view) return route.view;
  return narrow && settings.default_view === "week" ? "day" : settings.default_view;
}

function viewTitle(view: CalendarViewName, date: string, days: string[], narrow: boolean): string {
  switch (view) {
    case "day":
      // Phones only have room for a short date; the day's heading has the weekday.
      return formatDay(date, narrow ? "monthDayYear" : "long");
    case "month":
      return formatDay(date, "monthYear");
    case "week":
      return formatDayRange(days[0], days[days.length - 1], "monthYear");
    case "schedule":
      return formatDayRange(days[0], days[days.length - 1]);
  }
}

export function CalendarPage({ route }: { route: CalendarRoute }) {
  const cal = useCalendar();
  const session = useSession();
  const { zone, settings } = cal;
  const now = useNow();
  const todayDay = wallTime(now, zone).day;
  const view = useCalendarView(route);
  const narrow = useMediaQuery("(max-width: 600px)");
  const date = route.date ?? todayDay;
  const days = useMemo(() => visibleDays(view, date, settings.week_start), [view, date, settings.week_start]);
  const first = days[0];
  const last = days[days.length - 1];

  const q = useQuery({
    queryKey: [...keys.events, first, last, zone],
    queryFn: ({ signal }) =>
      api.events(isoInZone(dayStart(first, zone), zone), isoInZone(dayStart(addDays(last, 1), zone), zone), undefined, signal),
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  });
  const events = useMemo(() => (q.data?.events ?? []).filter((e) => !cal.hidden.has(e.calendar_id)), [q.data, cal.hidden]);

  // The calendar starts out in the zone of the device it is first used on.
  const zoneSaved = useRef(false);
  useEffect(() => {
    if (settings.time_zone || zoneSaved.current) return;
    zoneSaved.current = true;
    session.saveSettings({ calendar: { ...settings, time_zone: browserZone() } }).catch(() => {});
  }, [settings, session]);

  const go = (d: string, v = view) => navigate(calendarHref(v, d === todayDay ? null : d));
  const unit = viewNames[view].unit;
  useHotkeys({
    t: () => go(todayDay),
    j: () => go(stepDate(view, date, 1)),
    n: () => go(stepDate(view, date, 1)),
    k: () => go(stepDate(view, date, -1)),
    p: () => go(stepDate(view, date, -1)),
    d: () => go(date, "day"),
    w: () => go(date, "week"),
    m: () => go(date, "month"),
    a: () => go(date, "schedule"),
  });

  let body: ReactNode;
  if (q.isError && !q.data) {
    body = (
      <EmptyState icon={<CalendarX2 size={48} />} title="Couldn't load events">
        <p>{q.error instanceof Error ? q.error.message : "Something went wrong."}</p>
        <button className="btn" onClick={() => void q.refetch()}>
          Try again
        </button>
      </EmptyState>
    );
  } else if (view === "month") {
    body = <MonthView days={days} month={startOfMonth(date)} events={events} now={now} />;
  } else if (view === "schedule") {
    body = q.isPending ? null : <ScheduleView days={days} events={events} now={now} />;
  } else {
    body = <TimeGrid days={days} events={events} now={now} />;
  }

  return (
    <div className="cal-page">
      <div className="toolbar cal-toolbar">
        <button className="btn outline" onClick={() => go(todayDay)} title={`${formatDay(todayDay, "long")} (t)`}>
          Today
        </button>
        <button className="icon-btn" aria-label={`Previous ${unit}`} title={`Previous ${unit} (k)`} onClick={() => go(stepDate(view, date, -1))}>
          <ChevronLeft size={20} />
        </button>
        <button className="icon-btn" aria-label={`Next ${unit}`} title={`Next ${unit} (j)`} onClick={() => go(stepDate(view, date, 1))}>
          <ChevronRight size={20} />
        </button>
        <h1 className="toolbar-title cal-title" aria-live="polite">
          {viewTitle(view, date, days, narrow)}
        </h1>
        <span className="spacer" />
        <span className="cal-zone-label" title={`Times are shown in ${zone.replaceAll("_", " ")}`}>
          {zoneAbbr(now, zone)}
        </span>
        <Menu
          align="right"
          trigger={(p) => (
            <button className="btn outline cal-view-btn" {...p}>
              {viewNames[view].label}
              <ChevronDown size={16} />
            </button>
          )}
          items={(Object.keys(viewNames) as CalendarViewName[]).map((v) => ({
            label: viewNames[v].label,
            hint: viewNames[v].key,
            checked: v === view,
            onSelect: () => go(date, v),
          }))}
        />
      </div>
      {q.isFetching && (q.isPlaceholderData || q.isPending) && <div className="cal-loading" role="progressbar" aria-label="Loading events" />}
      {q.data?.more && <div className="banner warn cal-banner">There are too many events to show them all here. Pick a shorter view to see the rest.</div>}
      <div className="cal-body">{body}</div>
    </div>
  );
}

// --- Sidebar ---

export function CalendarSidebar({ route, collapsed, onNavigate }: { route: CalendarRoute; collapsed: boolean; onNavigate: () => void }) {
  const cal = useCalendar();
  const now = useNow();
  const todayDay = wallTime(now, cal.zone).day;
  const view = useCalendarView(route);
  const date = route.date ?? todayDay;
  const days = useMemo(() => visibleDays(view, date, cal.settings.week_start), [view, date, cal.settings.week_start]);
  const mine = cal.calendars.filter((c) => c.role === "owner" && !c.holiday_region);
  const others = cal.calendars.filter((c) => c.role !== "owner" || c.holiday_region);

  return (
    <nav className={"sidebar cal-sidebar" + (collapsed ? " collapsed" : "")} aria-label="Calendars">
      <div className="compose-wrap">
        <button className="compose-btn" onClick={() => cal.newEvent({ day: date })} title="Create event (c)">
          <Plus size={20} />
          <span>Create</span>
        </button>
      </div>
      {!collapsed && (
        <>
          <MiniMonth
            selected={date}
            todayDay={todayDay}
            first={view === "day" || view === "week" ? days[0] : ""}
            last={view === "day" || view === "week" ? days[days.length - 1] : ""}
            weekStart={cal.settings.week_start}
            onPick={(d) => {
              navigate(calendarHref(view, d === todayDay ? null : d));
              onNavigate();
            }}
          />
          <div className="nav-heading">
            <span>My calendars</span>
            <Menu
              align="right"
              trigger={(p) => (
                <button className="icon-btn small" aria-label="Add calendar" title="Add calendar" {...p}>
                  <Plus size={18} />
                </button>
              )}
              items={[
                { label: "Create new calendar", onSelect: () => cal.open({ kind: "create-calendar" }) },
                { label: "Browse calendars of holidays", onSelect: () => cal.open({ kind: "holidays" }) },
                { label: "Import events", onSelect: () => cal.open({ kind: "import" }) },
              ]}
            />
          </div>
          <div className="nav-section cal-list">
            {mine.map((c) => (
              <CalendarItem key={c.id} c={c} />
            ))}
          </div>
          {others.length > 0 && (
            <>
              <div className="nav-heading">
                <span>Other calendars</span>
              </div>
              <div className="nav-section cal-list">
                {others.map((c) => (
                  <CalendarItem key={c.id} c={c} />
                ))}
              </div>
            </>
          )}
          <WorldClock now={now} />
          <div className="cal-sidebar-foot">
            <Link to="/settings/calendar" className="link-btn" onClick={onNavigate}>
              <SettingsIcon size={16} />
              Calendar settings
            </Link>
          </div>
        </>
      )}
    </nav>
  );
}

function MiniMonth(props: {
  selected: string;
  todayDay: string;
  first: string;
  last: string;
  weekStart: number;
  onPick: (day: string) => void;
}) {
  const [month, setMonth] = useState(() => startOfMonth(props.selected));
  // Follows the calendar to other months.
  const selectedMonth = startOfMonth(props.selected);
  useEffect(() => setMonth(selectedMonth), [selectedMonth]);
  const start = startOfWeek(month, props.weekStart);
  const days = Array.from({ length: 42 }, (_, i) => addDays(start, i));
  return (
    <div className="mini-month">
      <div className="mini-head">
        <span className="mini-title">{formatDay(month, "monthYear")}</span>
        <button className="icon-btn tiny" aria-label="Previous month" onClick={() => setMonth(addMonths(month, -1))}>
          <ChevronLeft size={16} />
        </button>
        <button className="icon-btn tiny" aria-label="Next month" onClick={() => setMonth(addMonths(month, 1))}>
          <ChevronRight size={16} />
        </button>
      </div>
      <div className="mini-grid">
        {days.slice(0, 7).map((d) => (
          <span key={d} className="mini-dow" aria-hidden="true">
            {formatDay(d, "weekdayNarrow")}
          </span>
        ))}
        {days.map((d) => {
          const cls =
            "mini-day" +
            (d.slice(0, 7) !== month.slice(0, 7) ? " other" : "") +
            (d === props.todayDay ? " today" : "") +
            (d === props.selected ? " selected" : "") +
            (d >= props.first && d <= props.last ? " in-range" : "");
          return (
            <button
              key={d}
              className={cls}
              aria-label={formatDay(d, "long")}
              aria-current={d === props.todayDay ? "date" : undefined}
              onClick={() => props.onPick(d)}
            >
              {Number(d.slice(8))}
            </button>
          );
        })}
      </div>
    </div>
  );
}

function CalendarItem({ c }: { c: Calendar }) {
  const cal = useCalendar();
  const qc = useQueryClient();
  const toast = useToast();
  const dialogs = useDialogs();
  const shown = !cal.hidden.has(c.id);
  const name = calendarName(c);
  const owned = c.role === "owner" && !c.holiday_region;

  const setColor = async (color: string) => {
    qc.setQueryData<Calendar[]>(keys.calendars, (list) => list?.map((x) => (x.id === c.id ? { ...x, color } : x)));
    try {
      await api.updateCalendar(c.id, { color });
    } catch (err) {
      toast.error(err);
    }
    void qc.invalidateQueries({ queryKey: keys.calendars });
  };

  const remove = async () => {
    const ok = await dialogs.confirm(
      owned
        ? {
            title: `Delete “${name}”?`,
            message: "All of its events are deleted, and the people it is shared with can no longer see it. Guests of its meetings are not told.",
            confirmLabel: "Delete",
            danger: true,
          }
        : {
            title: `Remove “${name}”?`,
            message: c.holiday_region
              ? "Its holidays are no longer shown. You can add it again from the holiday calendars."
              : "It is no longer shown in your list. The owner has to share it again for you to see it.",
            confirmLabel: "Remove",
            danger: true,
          },
    );
    if (!ok) return;
    try {
      await api.deleteCalendar(c.id);
      toast.show({ message: owned ? `Deleted “${name}”.` : `Removed “${name}”.` });
    } catch (err) {
      toast.error(err);
    }
    void qc.invalidateQueries({ queryKey: keys.calendars });
    void qc.invalidateQueries({ queryKey: keys.events });
  };

  return (
    <div className="nav-item cal-item">
      <label className="cal-check" title={c.role === "owner" ? name : `${name} (${c.owner_email})`}>
        <input
          type="checkbox"
          checked={shown}
          onChange={(e) => cal.setHidden(c.id, !e.target.checked)}
          style={{ "--cal": c.color } as CSSProperties}
        />
        <span className="nav-label">{name}</span>
      </label>
      <div className="nav-menu">
        <Popover
          role="menu"
          className="menu-popover cal-item-menu"
          align="right"
          trigger={(p) => (
            <button className="icon-btn small" aria-label={`Options for ${name}`} {...p}>
              <EllipsisVertical size={16} />
            </button>
          )}
        >
          {(close) => (
            <>
              <MenuList
                close={close}
                items={[
                  { label: "Display this only", onSelect: () => cal.showOnly(c.id) },
                  { label: owned ? "Settings and sharing" : "Settings", onSelect: () => cal.open({ kind: "calendar-settings", calendar: c }) },
                  !(c.role === "owner" && c.is_default) && { label: owned ? "Delete" : "Remove", danger: true, onSelect: () => void remove() },
                ]}
              />
              <div className="cal-swatches" role="group" aria-label="Color">
                {calendarColors.map((x) => (
                  <button
                    key={x.color}
                    type="button"
                    role="menuitemradio"
                    aria-checked={c.color.toLowerCase() === x.color}
                    className="swatch"
                    style={{ background: x.color }}
                    title={x.name}
                    aria-label={x.name}
                    onClick={() => {
                      close();
                      void setColor(x.color);
                    }}
                  />
                ))}
              </div>
            </>
          )}
        </Popover>
      </div>
    </div>
  );
}

function WorldClock({ now }: { now: number }) {
  const cal = useCalendar();
  const zones = (cal.settings.extra_zones ?? []).filter((z) => isValidZone(z.zone));
  if (zones.length === 0) return null;
  const here = wallTime(now, cal.zone).day;
  return (
    <>
      <div className="nav-heading">
        <span>World clock</span>
      </div>
      <ul className="world-clock">
        {zones.map((z) => {
          const diff = diffDays(wallTime(now, z.zone).day, here);
          return (
            <li key={z.zone} title={`${z.zone.replaceAll("_", " ")} (${zoneAbbr(now, z.zone)})`}>
              <span className="wc-name">{z.label || zoneCity(z.zone)}</span>
              <span className="wc-time">
                {formatTime(now, z.zone)}
                {diff !== 0 && <span className="wc-day">{diff > 0 ? " +1 day" : " −1 day"}</span>}
              </span>
            </li>
          );
        })}
      </ul>
    </>
  );
}
