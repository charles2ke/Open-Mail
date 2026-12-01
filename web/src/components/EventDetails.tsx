import { useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  AlignLeft,
  CalendarDays,
  CircleCheck,
  CircleHelp,
  CircleX,
  Lock,
  Mail,
  MapPin,
  Pencil,
  Plane,
  Trash2,
  Users,
} from "lucide-react";
import { api } from "../api";
import { calendarName, useCalendar } from "../calendarContext";
import { formatWhen, isValidZone, offsetAt, zoneCity } from "../calendarTime";
import { keys } from "../queries";
import { useSession } from "../session";
import type { CalendarEvent, EventScope, PartStatus } from "../types";
import { plural } from "../util";
import { eventTitle, myAnswer } from "./CalendarViews";
import { Avatar } from "./common";
import { useComposer } from "./Composer";
import { Modal, useDialogs } from "./Dialog";
import { useToast } from "./Toasts";

export const answerWords: Record<PartStatus, string> = {
  accepted: "Yes",
  declined: "No",
  tentative: "Maybe",
  "needs-action": "Awaiting",
};

/** Text with its web addresses as links. */
export function Linkified({ text }: { text: string }) {
  const parts = text.split(/(https?:\/\/[^\s<>"]*[^\s<>".,;:!?)\]'])/g);
  return (
    <>
      {parts.map((p, i) =>
        i % 2 ? (
          <a key={i} href={p} target="_blank" rel="noopener noreferrer">
            {p}
          </a>
        ) : (
          p
        ),
      )}
    </>
  );
}

export function StatusBadge({ status }: { status: PartStatus }) {
  if (status === "accepted") return <CircleCheck size={14} className="evd-badge yes" aria-label="Yes" />;
  if (status === "declined") return <CircleX size={14} className="evd-badge no" aria-label="No" />;
  if (status === "tentative") return <CircleHelp size={14} className="evd-badge maybe" aria-label="Maybe" />;
  return null;
}

function Row({ icon, children, label }: { icon: ReactNode; children: ReactNode; label?: string }) {
  return (
    <div className="evd-row" aria-label={label} role={label ? "group" : undefined}>
      <span className="evd-icon" aria-hidden="true">
        {icon}
      </span>
      <div className="evd-text">{children}</div>
    </div>
  );
}

function Person({ email, name, status, note, you }: { email: string; name: string; status?: PartStatus; note?: string; you: boolean }) {
  return (
    <li className="evd-person">
      <span className="evd-avatar">
        <Avatar address={{ name, address: email }} size={28} />
        {status && <StatusBadge status={status} />}
      </span>
      <span className="evd-person-text">
        <span className="evd-person-name" title={email}>
          {you ? `${name || email} (you)` : name || email}
        </span>
        {note && <span className="muted small">{note}</span>}
      </span>
    </li>
  );
}

const oofDecline = {
  "": "Invitations during this time are not declined",
  new: "New invitations during this time are declined",
  all: "New and existing invitations during this time are declined",
};

export function EventDetails(props: { event: CalendarEvent; onChange: (ev: CalendarEvent) => void; onClose: () => void }) {
  const ev = props.event;
  const cal = useCalendar();
  const session = useSession();
  const qc = useQueryClient();
  const toast = useToast();
  const dialogs = useDialogs();
  const composer = useComposer();
  const [busy, setBusy] = useState(false);
  const c = cal.byId.get(ev.calendar_id);
  const { zone } = cal;
  const start = Date.parse(ev.start);
  const end = Date.parse(ev.end);
  const invitation = !!ev.invited_as;
  const answer = myAnswer(ev);
  const cancelled = ev.status === "cancelled";
  const canAnswer = invitation && c?.role === "owner" && !cancelled;
  const canEdit = ev.can_edit && !ev.holiday && !ev.private;
  const canDelete = ev.can_edit && !ev.holiday;
  const isMine = (addr: string) => session.mine.has(addr.toLowerCase());
  const isOrganizer = (addr: string) => !!ev.organizer && addr.toLowerCase() === ev.organizer.toLowerCase();
  const people: { email: string; name: string; status?: PartStatus; note?: string }[] = ev.guests.map((g) => ({
    email: g.email,
    name: g.name,
    status: g.status,
    note: isOrganizer(g.email) ? "Organizer" : g.optional ? "Optional" : undefined,
  }));
  if (ev.organizer && people.length && !people.some((p) => isOrganizer(p.email))) {
    // Organizers go to their own events.
    people.unshift({ email: ev.organizer, name: ev.organizer_name, status: "accepted", note: "Organizer" });
  }
  const others = people.filter((p) => !isMine(p.email));
  const counts = people.reduce(
    (n, p) => {
      if (p.status) n[p.status]++;
      return n;
    },
    { accepted: 0, declined: 0, tentative: 0, "needs-action": 0 } as Record<PartStatus, number>,
  );
  const summary = (["accepted", "declined", "tentative", "needs-action"] as const)
    .filter((s) => counts[s] > 0)
    .map((s) => `${counts[s]} ${answerWords[s].toLowerCase()}`)
    .join(", ");
  const otherZone = !ev.all_day && !!ev.time_zone && isValidZone(ev.time_zone) && offsetAt(start, ev.time_zone) !== offsetAt(start, zone);
  const refresh = () => void qc.invalidateQueries({ queryKey: keys.events });

  const reply = async (status: PartStatus) => {
    let scope: "this" | "all" = "all";
    if (ev.recurring) {
      const s = await cal.askScope("Reply to a recurring event", ["this", "all"]);
      if (!s) return;
      scope = s === "this" ? "this" : "all";
    }
    setBusy(true);
    try {
      props.onChange(await api.rsvp(ev.id, status, { instance: ev.instance, scope }));
      toast.show({ message: `Replied “${answerWords[status]}” to ${ev.organizer_name || ev.organizer}.` });
      refresh();
    } catch (err) {
      toast.error(err);
    } finally {
      setBusy(false);
    }
  };

  const remove = async () => {
    let scope: EventScope = "all";
    if (ev.recurring) {
      const s = await cal.askScope("Delete a recurring event", invitation ? ["this", "all"] : ["this", "following", "all"]);
      if (!s) return;
      scope = s;
    }
    let notify = false;
    if (!invitation && ev.guests.length > 0 && !cancelled) {
      const send = await cal.askNotify({
        title: "Cancel the meeting?",
        message: `Send the guests of “${eventTitle(ev)}” an email that it is cancelled?`,
        send: "Send",
        dontSend: "Don't send",
      });
      if (send === null) return;
      notify = send;
    } else if (invitation && answer !== "declined" && !cancelled) {
      const send = await cal.askNotify({
        title: "Decline the invitation?",
        message: `Let ${ev.organizer_name || ev.organizer} know you won't attend “${eventTitle(ev)}”?`,
        send: "Send",
        dontSend: "Don't send",
      });
      if (send === null) return;
      notify = send;
    } else if (!ev.recurring) {
      const ok = await dialogs.confirm({ title: `Delete “${eventTitle(ev)}”?`, confirmLabel: "Delete", danger: true });
      if (!ok) return;
    }
    setBusy(true);
    try {
      await api.deleteEvent(ev.id, scope, ev.instance, notify);
      toast.show({ message: notify ? "Event deleted. Guests will be told." : "Event deleted." });
      refresh();
      props.onClose();
    } catch (err) {
      toast.error(err);
      setBusy(false);
    }
  };

  const actions = (
    <>
      {canEdit && (
        <button className="icon-btn" aria-label="Edit event" title="Edit event" disabled={busy} onClick={() => cal.editEvent(ev)}>
          <Pencil size={18} />
        </button>
      )}
      {canDelete && (
        <button className="icon-btn" aria-label="Delete event" title="Delete event" disabled={busy} onClick={() => void remove()}>
          <Trash2 size={18} />
        </button>
      )}
      {!ev.private && others.length > 0 && (
        <button
          className="icon-btn"
          aria-label="Email guests"
          title="Email guests"
          onClick={() => {
            props.onClose();
            composer.compose({ to: others.map((p) => ({ name: p.name, address: p.email })), subject: ev.title });
          }}
        >
          <Mail size={18} />
        </button>
      )}
    </>
  );

  return (
    <Modal
      title={eventTitle(ev)}
      onClose={props.onClose}
      className="event-details"
      actions={actions}
      footer={
        canAnswer && (
          <div className="evd-rsvp" role="group" aria-label="Going?">
            <span>Going?</span>
            {(["accepted", "declined", "tentative"] as const).map((s) => (
              <button
                key={s}
                className={"btn small" + (answer === s ? " primary" : " outline")}
                aria-pressed={answer === s}
                disabled={busy}
                onClick={() => void reply(s)}
              >
                {answerWords[s]}
              </button>
            ))}
          </div>
        )
      }
    >
      {cancelled && <div className="banner danger evd-banner">This event was cancelled{invitation ? " by the organizer" : ""}.</div>}
      {canAnswer && answer === "needs-action" && !cancelled && (
        <div className="banner evd-banner">{ev.organizer_name || ev.organizer} invited you. Let them know if you are going.</div>
      )}
      <Row icon={<span className="evd-color" style={{ background: c?.color ?? "#1a73e8" }} />}>
        <div className="evd-when">{formatWhen(start, end, ev.all_day, zone)}</div>
        {otherZone && (
          <div className="muted small">
            {formatWhen(start, end, false, ev.time_zone)} ({zoneCity(ev.time_zone)} time)
          </div>
        )}
        {ev.repeat && <div className="muted small">{ev.repeat}</div>}
      </Row>
      {ev.kind === "out_of_office" && (
        <Row icon={<Plane size={20} />}>
          <div>Out of office</div>
          <div className="muted small">{oofDecline[ev.oof_decline]}</div>
          {ev.oof_reply && <div className="muted small">Mail during this time gets an automatic reply</div>}
          {ev.oof_message && <blockquote className="evd-quote">{ev.oof_message}</blockquote>}
        </Row>
      )}
      {ev.location && (
        <Row icon={<MapPin size={20} />} label="Location">
          <Linkified text={ev.location} />
        </Row>
      )}
      {people.length > 0 && (
        <Row icon={<Users size={20} />} label="Guests">
          <div>{plural(people.length, "guest")}</div>
          {summary && <div className="muted small">{summary}</div>}
          <ul className="evd-people">
            {people.map((p) => (
              <Person key={p.email} {...p} you={isMine(p.email)} />
            ))}
          </ul>
        </Row>
      )}
      {ev.description && (
        <Row icon={<AlignLeft size={20} />} label="Description">
          <div className="evd-desc">
            <Linkified text={ev.description} />
          </div>
        </Row>
      )}
      {ev.private && (
        <Row icon={<Lock size={20} />}>
          <div className="muted">Only free/busy information is shared from this calendar.</div>
        </Row>
      )}
      <Row icon={<CalendarDays size={20} />} label="Calendar">
        <div>{c ? calendarName(c) : "Calendar"}</div>
        {c && c.role !== "owner" && <div className="muted small">Shared by {c.owner_name || c.owner_email}</div>}
        {!ev.holiday && !ev.private && <div className="muted small">{ev.busy ? "Busy" : "Free"}</div>}
      </Row>
    </Modal>
  );
}
