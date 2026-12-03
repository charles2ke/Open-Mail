import { createContext, useContext } from "react";
import type { Calendar, CalendarEvent, CalendarSettings, EventKind, EventScope, Settings } from "./types";

export const defaultCalendarSettings: CalendarSettings = {
  time_zone: "",
  extra_zones: [],
  week_start: 0,
  default_duration: 30,
  default_view: "week",
  auto_add_invites: "all",
};

/** The user's calendar settings, with defaults for anything missing. */
export function calendarSettingsOf(s: Settings): CalendarSettings {
  return { ...defaultCalendarSettings, ...s.calendar, extra_zones: s.calendar?.extra_zones ?? [] };
}

/** What a new event starts out with. */
export interface NewEventInit {
  /** Start and end of a timed event. */
  start?: number;
  end?: number;
  /** The day of a new event, or the first day of an all-day one. */
  day?: string;
  /** The last day of an all-day event. */
  lastDay?: string;
  allDay?: boolean;
  kind?: EventKind;
  title?: string;
}

export type CalendarDialog =
  | { kind: "create-calendar" }
  | { kind: "holidays" }
  | { kind: "calendar-settings"; calendar: Calendar }
  | { kind: "import"; calendar?: Calendar };

/** Whether to email the guests of an event about a change. */
export interface NotifyQuestion {
  title: string;
  message: string;
  send: string;
  dontSend: string;
}

export interface CalendarUI {
  /** The time zone the calendar is shown in. */
  zone: string;
  settings: CalendarSettings;
  calendars: Calendar[];
  byId: Map<number, Calendar>;
  /** Calendars whose events are not shown. */
  hidden: Set<number>;
  setHidden: (id: number, hidden: boolean) => void;
  showOnly: (id: number) => void;
  newEvent: (init?: NewEventInit) => void;
  editEvent: (ev: CalendarEvent) => void;
  showEvent: (ev: CalendarEvent) => void;
  open: (d: CalendarDialog) => void;
  /** Asks which events of a recurring event a change is for; null if the user cancels. */
  askScope: (title: string, options: EventScope[]) => Promise<EventScope | null>;
  /** Asks whether to email guests; null if the user cancels. */
  askNotify: (q: NotifyQuestion) => Promise<boolean | null>;
}

export const CalendarContext = createContext<CalendarUI | null>(null);

export function useCalendar(): CalendarUI {
  const c = useContext(CalendarContext);
  if (!c) throw new Error("useCalendar outside of CalendarProvider");
  return c;
}

export const calendarColors: { color: string; name: string }[] = [
  { color: "#1a73e8", name: "Cobalt" },
  { color: "#d50000", name: "Tomato" },
  { color: "#f4511e", name: "Tangerine" },
  { color: "#f6bf26", name: "Banana" },
  { color: "#33b679", name: "Basil" },
  { color: "#039be5", name: "Peacock" },
  { color: "#7986cb", name: "Lavender" },
  { color: "#8e24aa", name: "Grape" },
  { color: "#e67c73", name: "Flamingo" },
  { color: "#616161", name: "Graphite" },
];

/** The name of a calendar as the user sees it; others' unrenamed default calendars go by their owner. */
export function calendarName(c: Calendar): string {
  if (c.role !== "owner" && c.is_default && c.name === "Calendar") return c.owner_name || c.owner_email;
  return c.name;
}

/** The calendars whose events the user can add and change, with the owned ones first. */
export function writableCalendars(calendars: Calendar[], ownedOnly = false): Calendar[] {
  return calendars
    .filter((c) => c.can_edit && (!ownedOnly || c.role === "owner"))
    .sort((a, b) => Number(b.role === "owner") - Number(a.role === "owner") || Number(b.is_default) - Number(a.is_default));
}
