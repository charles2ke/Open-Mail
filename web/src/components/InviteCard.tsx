import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { CalendarCheck, CalendarDays, CalendarX2, Clock, MapPin, Repeat, UserRound, Users } from "lucide-react";
import { api } from "../api";
import { useCalendar } from "../calendarContext";
import { formatWhen, isValidZone, offsetAt, utcDay, wallTime, zoneCity } from "../calendarTime";
import { keys } from "../queries";
import { navigate } from "../router";
import type { Invite, PartStatus } from "../types";
import { calendarHref } from "../views";
import { answerWords, Linkified, StatusBadge } from "./EventDetails";
import { useToast } from "./Toasts";

const replied: Record<PartStatus, string> = {
  accepted: "accepted",
  declined: "declined",
  tentative: "tentatively accepted",
  "needs-action": "hasn't answered",
};

const shownGuests = 6;

/** The event in a message: an invitation, its update or cancellation, a reply, or a published event. */
export function InviteCard({ messageId, invite: inv, onChange }: { messageId: number; invite: Invite; onChange: (inv: Invite) => void }) {
  const cal = useCalendar();
  const qc = useQueryClient();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const start = Date.parse(inv.start);
  const end = Date.parse(inv.end);
  const { zone } = cal;
  const timed = !inv.all_day && !!inv.when;
  const otherZone = timed && isValidZone(inv.time_zone) && offsetAt(start, inv.time_zone) !== offsetAt(start, zone);
  const organizer = inv.organizer_name || inv.organizer;
  const title = inv.title || "(No title)";
  const reply = inv.method === "REPLY";
  const cancelled = inv.cancelled || inv.method === "CANCEL";

  const answer = async (status?: PartStatus) => {
    setBusy(true);
    try {
      onChange(await api.answerInvite(messageId, status));
      void qc.invalidateQueries({ queryKey: keys.events });
      toast.show({ message: status ? `Replied “${answerWords[status]}” to ${organizer}.` : "Added to your calendar." });
    } catch (err) {
      toast.error(err);
    } finally {
      setBusy(false);
    }
  };

  const open = () => {
    const day = inv.all_day ? utcDay(start) : wallTime(start, zone).day;
    navigate(calendarHref(cal.settings.default_view, day));
  };

  let heading = title;
  if (reply && inv.reply_from) {
    const who = inv.guests.find((g) => g.email.toLowerCase() === inv.reply_from)?.name || inv.reply_from;
    heading = `${who} ${(inv.reply_status && replied[inv.reply_status]) || "replied"}: ${title}`;
  } else if (cancelled) {
    heading = `Cancelled: ${title}`;
  } else if (inv.method === "REQUEST") {
    heading = `Invitation: ${title}`;
  }
  const Icon = cancelled ? CalendarX2 : reply ? CalendarCheck : CalendarDays;
  const guests = inv.guests.slice(0, shownGuests);

  return (
    <section className={"invite-card" + (cancelled ? " cancelled" : "")} aria-label="Calendar event">
      <div className="invite-head">
        <span className="invite-icon" aria-hidden="true">
          <Icon size={22} />
        </span>
        <h3>{heading}</h3>
      </div>
      <dl className="invite-facts">
        {inv.when && (
          <div>
            <dt>
              <Clock size={14} aria-hidden="true" /> When
            </dt>
            <dd>
              {formatWhen(start, end, inv.all_day, zone)}
              {otherZone && (
                <span className="muted small">
                  {" "}
                  ({inv.when}, {zoneCity(inv.time_zone)} time)
                </span>
              )}
            </dd>
          </div>
        )}
        {inv.repeat && (
          <div>
            <dt>
              <Repeat size={14} aria-hidden="true" /> Repeats
            </dt>
            <dd>{inv.repeat}</dd>
          </div>
        )}
        {inv.location && (
          <div>
            <dt>
              <MapPin size={14} aria-hidden="true" /> Where
            </dt>
            <dd>
              <Linkified text={inv.location} />
            </dd>
          </div>
        )}
        {inv.organizer && (
          <div>
            <dt>
              <UserRound size={14} aria-hidden="true" /> Organizer
            </dt>
            <dd title={inv.organizer}>{organizer}</dd>
          </div>
        )}
        {guests.length > 0 && !reply && (
          <div>
            <dt>
              <Users size={14} aria-hidden="true" /> Guests
            </dt>
            <dd>
              <ul className="invite-guests">
                {guests.map((g) => (
                  <li key={g.email} title={g.email}>
                    {g.name || g.email}
                    <StatusBadge status={g.status} />
                    {g.optional && <span className="muted small"> (optional)</span>}
                  </li>
                ))}
                {inv.guests.length > shownGuests && <li className="muted">and {inv.guests.length - shownGuests} more</li>}
              </ul>
            </dd>
          </div>
        )}
      </dl>
      {inv.comment && <blockquote className="evd-quote">{inv.comment}</blockquote>}
      {inv.outdated && <p className="muted small">The organizer changed this event since; your calendar has the newer version.</p>}
      {cancelled && inv.event_id > 0 && (
        <p className="muted small">
          {inv.event_cancelled ? "The event is cancelled in your calendar." : "The event is still in your calendar."}
        </p>
      )}
      {(inv.can_respond || inv.can_add || inv.event_id > 0) && (
        <div className="invite-actions">
          {inv.can_respond && (
            <div className="evd-rsvp" role="group" aria-label="Going?">
              <span>Going?</span>
              {(["accepted", "declined", "tentative"] as const).map((s) => (
                <button
                  key={s}
                  className={"btn small" + (inv.my_status === s ? " primary" : " outline")}
                  aria-pressed={inv.my_status === s}
                  disabled={busy}
                  onClick={() => void answer(s)}
                >
                  {answerWords[s]}
                </button>
              ))}
            </div>
          )}
          <span className="spacer" />
          {inv.can_add && (
            <button className={"btn small" + (inv.can_respond ? "" : " primary")} disabled={busy} onClick={() => void answer()}>
              Add to calendar
            </button>
          )}
          {inv.event_id > 0 && (
            <button className="btn small" onClick={open}>
              View in calendar
            </button>
          )}
        </div>
      )}
    </section>
  );
}
