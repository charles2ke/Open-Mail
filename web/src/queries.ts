import { useQuery } from "@tanstack/react-query";
import { api } from "./api";
import type { Calendar, Label, Mailbox } from "./types";

export const keys = {
  session: ["session"] as const,
  mailboxes: ["mailboxes"] as const,
  labels: ["labels"] as const,
  conversations: ["conversations"] as const,
  thread: ["thread"] as const,
  message: ["message"] as const,
  outbox: ["outbox"] as const,
  calendars: ["calendars"] as const,
  events: ["events"] as const,
};

const emptyMailboxes: Mailbox[] = [];
const emptyLabels: Label[] = [];
const emptyCalendars: Calendar[] = [];

export function useMailboxes() {
  const q = useQuery({ queryKey: keys.mailboxes, queryFn: api.mailboxes, staleTime: 30_000 });
  return { ...q, mailboxes: q.data ?? emptyMailboxes };
}

export function useLabels() {
  const q = useQuery({ queryKey: keys.labels, queryFn: api.labels, staleTime: 30_000 });
  return { ...q, labels: q.data ?? emptyLabels };
}

export function useCalendars(enabled = true) {
  const q = useQuery({ queryKey: keys.calendars, queryFn: api.calendars, staleTime: 30_000, enabled });
  return { ...q, calendars: q.data ?? emptyCalendars };
}
