import { useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Download, Trash2, Upload, X } from "lucide-react";
import { api, calendarExportURL } from "../api";
import { calendarColors, calendarName, useCalendar, writableCalendars, type CalendarDialog } from "../calendarContext";
import { keys } from "../queries";
import type { Calendar, CalendarShare, CalendarSharing } from "../types";
import { isValidEmail } from "../util";
import { Avatar, CopyButton, Spinner } from "./common";
import { Modal, useDialogs } from "./Dialog";
import { useToast } from "./Toasts";

const roleLabels: Record<CalendarShare["role"], string> = {
  read: "See all event details",
  write: "Make changes to events",
  freebusy: "See only free/busy (hide details)",
};

export const holidayColor = "#33b679";

function ColorPicker({ value, onChange }: { value: string; onChange: (color: string) => void }) {
  return (
    <div className="field">
      <span id="cal-color-label">Color</span>
      <div className="swatches" role="radiogroup" aria-labelledby="cal-color-label">
        {calendarColors.map((c) => {
          const on = value.toLowerCase() === c.color;
          return (
            <button
              key={c.color}
              type="button"
              className="swatch"
              role="radio"
              aria-checked={on}
              aria-label={c.name}
              title={c.name}
              style={{ background: c.color }}
              onClick={() => onChange(c.color)}
            >
              {on && <Check size={16} />}
            </button>
          );
        })}
      </div>
    </div>
  );
}

function CreateCalendar({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient();
  const toast = useToast();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [color, setColor] = useState(calendarColors[5].color);
  const [saving, setSaving] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!name.trim() || saving) return;
    setSaving(true);
    try {
      const c = await api.createCalendar({ name: name.trim(), description, color });
      await qc.invalidateQueries({ queryKey: keys.calendars });
      toast.show({ message: `Created “${c.name}”.` });
      onClose();
    } catch (err) {
      toast.error(err);
      setSaving(false);
    }
  };
  return (
    <Modal
      title="New calendar"
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" form="new-calendar-form" className="btn primary" disabled={!name.trim() || saving}>
            Create calendar
          </button>
        </>
      }
    >
      <form id="new-calendar-form" className="dialog-form" onSubmit={(e) => void submit(e)}>
        <label className="field">
          <span>Name</span>
          <input value={name} maxLength={100} autoFocus onChange={(e) => setName(e.target.value)} />
        </label>
        <label className="field">
          <span>Description</span>
          <textarea rows={2} maxLength={1000} value={description} onChange={(e) => setDescription(e.target.value)} />
        </label>
        <ColorPicker value={color} onChange={setColor} />
      </form>
    </Modal>
  );
}

function HolidayPicker({ onClose }: { onClose: () => void }) {
  const cal = useCalendar();
  const qc = useQueryClient();
  const toast = useToast();
  const regions = useQuery({ queryKey: ["holiday-regions"], queryFn: api.holidayRegions, staleTime: Infinity });
  const [busy, setBusy] = useState("");
  const added = new Map(cal.calendars.filter((c) => c.holiday_region && c.role === "owner").map((c) => [c.holiday_region, c]));
  const toggle = async (code: string, name: string) => {
    setBusy(code);
    try {
      const c = added.get(code);
      if (c) {
        await api.deleteCalendar(c.id);
        toast.show({ message: `Removed holidays in ${name}.` });
      } else {
        const created = await api.createCalendar({ holiday_region: code, color: holidayColor });
        cal.setHidden(created.id, false);
        toast.show({ message: `Added holidays in ${name}.` });
      }
      await qc.invalidateQueries({ queryKey: keys.calendars });
      void qc.invalidateQueries({ queryKey: keys.events });
    } catch (err) {
      toast.error(err);
    } finally {
      setBusy("");
    }
  };
  return (
    <Modal
      title="Holiday calendars"
      onClose={onClose}
      footer={
        <button className="btn primary" onClick={onClose}>
          Done
        </button>
      }
    >
      <p className="dialog-message">Show the public holidays of a country in your calendar.</p>
      {regions.isPending ? (
        <Spinner />
      ) : regions.error ? (
        <p className="error-text">{regions.error.message}</p>
      ) : (
        <ul className="holiday-list" aria-label="Countries">
          {regions.data.map((r) => (
            <li key={r.code}>
              <label className="check">
                <input
                  type="checkbox"
                  checked={added.has(r.code)}
                  disabled={!!busy}
                  onChange={() => void toggle(r.code, r.name)}
                />
                <span>{r.name}</span>
                {busy === r.code && <span className="muted small">Saving…</span>}
              </label>
            </li>
          ))}
        </ul>
      )}
    </Modal>
  );
}

function absoluteURL(url: string): string {
  try {
    return new URL(url, window.location.origin).href;
  } catch {
    return url;
  }
}

function Sharing({ calendar }: { calendar: Calendar }) {
  const qc = useQueryClient();
  const toast = useToast();
  const dialogs = useDialogs();
  const key = ["calendar-sharing", calendar.id];
  const q = useQuery({ queryKey: key, queryFn: () => api.calendarSharing(calendar.id) });
  const [email, setEmail] = useState("");
  const [role, setRole] = useState<CalendarShare["role"]>("read");
  const [busy, setBusy] = useState(false);
  const run = async (fn: () => Promise<CalendarSharing>, message?: string) => {
    setBusy(true);
    try {
      qc.setQueryData(key, await fn());
      void qc.invalidateQueries({ queryKey: keys.calendars });
      if (message) toast.show({ message });
      return true;
    } catch (err) {
      toast.error(err);
      return false;
    } finally {
      setBusy(false);
    }
  };
  const share = async (e: FormEvent) => {
    e.preventDefault();
    const addr = email.trim();
    if (!isValidEmail(addr)) {
      toast.show({ message: `“${addr}” is not a valid email address.`, error: true });
      return;
    }
    if (await run(() => api.shareCalendar(calendar.id, addr, role), `Shared with ${addr}.`)) setEmail("");
  };
  if (q.isPending) return <Spinner />;
  if (q.error) return <p className="error-text">{q.error.message}</p>;
  const { shares, feed_url } = q.data;
  return (
    <>
      <section className="cal-section" aria-labelledby="share-head">
        <h3 id="share-head">Share with specific people</h3>
        <p className="muted small">People with an account on this server see the calendar in their list.</p>
        {shares.length > 0 && (
          <ul className="share-list">
            {shares.map((s) => (
              <li key={s.email}>
                <Avatar address={{ name: s.name, address: s.email }} size={32} />
                <span className="share-who">
                  <span>{s.name || s.email}</span>
                  {s.name && <span className="muted small">{s.email}</span>}
                </span>
                <select
                  aria-label={`Permission of ${s.email}`}
                  value={s.role}
                  disabled={busy}
                  onChange={(e) => void run(() => api.shareCalendar(calendar.id, s.email, e.target.value as CalendarShare["role"]))}
                >
                  {Object.entries(roleLabels).map(([r, label]) => (
                    <option key={r} value={r}>
                      {label}
                    </option>
                  ))}
                </select>
                <button
                  className="icon-btn small"
                  aria-label={`Stop sharing with ${s.email}`}
                  title="Stop sharing"
                  disabled={busy}
                  onClick={() => void run(() => api.unshareCalendar(calendar.id, s.email), `Stopped sharing with ${s.email}.`)}
                >
                  <X size={18} />
                </button>
              </li>
            ))}
          </ul>
        )}
        <form className="share-form" onSubmit={(e) => void share(e)}>
          <input
            type="email"
            aria-label="Email address to share with"
            placeholder="Add email address"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
          />
          <select aria-label="Permission" value={role} onChange={(e) => setRole(e.target.value as CalendarShare["role"])}>
            {Object.entries(roleLabels).map(([r, label]) => (
              <option key={r} value={r}>
                {label}
              </option>
            ))}
          </select>
          <button type="submit" className="btn outline" disabled={busy || !email.trim()}>
            Share
          </button>
        </form>
      </section>
      <section className="cal-section" aria-labelledby="feed-head">
        <h3 id="feed-head">Secret address in iCal format</h3>
        <label className="check">
          <span className="switch">
            <input
              type="checkbox"
              checked={!!feed_url}
              disabled={busy}
              onChange={(e) => void run(() => api.setCalendarFeed(calendar.id, e.target.checked))}
            />
            <span />
          </span>
          Let apps subscribe to this calendar with a secret address
        </label>
        {feed_url && (
          <>
            <div className="feed-url">
              <input readOnly aria-label="Secret address" value={absoluteURL(feed_url)} onFocus={(e) => e.target.select()} />
              <CopyButton text={absoluteURL(feed_url)} label="Copy address" />
            </div>
            <p className="muted small">
              Anyone with this address can see all event details. Don't share it.{" "}
              <button
                type="button"
                className="link-btn"
                disabled={busy}
                onClick={async () => {
                  const ok = await dialogs.confirm({
                    title: "Reset the secret address?",
                    message: "Apps that use the current address stop getting updates.",
                    confirmLabel: "Reset",
                  });
                  if (ok) void run(() => api.setCalendarFeed(calendar.id, true), "The secret address was reset.");
                }}
              >
                Reset
              </button>
            </p>
          </>
        )}
      </section>
    </>
  );
}

function CalendarSettings({ calendar: initial, onClose }: { calendar: Calendar; onClose: () => void }) {
  const cal = useCalendar();
  const qc = useQueryClient();
  const toast = useToast();
  const dialogs = useDialogs();
  const c = cal.byId.get(initial.id) ?? initial;
  const owner = c.role === "owner";
  const holiday = !!c.holiday_region;
  const [name, setName] = useState(c.name);
  const [description, setDescription] = useState(c.description);
  const [saving, setSaving] = useState(false);
  const dirty = owner && !holiday && (name.trim() !== c.name || description.trim() !== c.description);

  const save = async (body: { name?: string; description?: string; color?: string }, message?: string) => {
    setSaving(true);
    try {
      const updated = await api.updateCalendar(c.id, body);
      qc.setQueryData<Calendar[]>(keys.calendars, (list) => list?.map((x) => (x.id === c.id ? updated : x)));
      void qc.invalidateQueries({ queryKey: keys.calendars });
      if (message) toast.show({ message });
    } catch (err) {
      toast.error(err);
    } finally {
      setSaving(false);
    }
  };

  const remove = async () => {
    const title = owner && !holiday ? `Delete “${calendarName(c)}”?` : `Remove “${calendarName(c)}”?`;
    const message =
      owner && !holiday
        ? "All of its events are deleted, and people you shared it with lose access. Guests of its meetings are not told."
        : owner
          ? "You can add it again from Browse calendars of holidays."
          : `You stop seeing this calendar until ${c.owner_name || c.owner_email} shares it again.`;
    const ok = await dialogs.confirm({ title, message, confirmLabel: owner && !holiday ? "Delete" : "Remove", danger: true });
    if (!ok) return;
    try {
      await api.deleteCalendar(c.id);
      await qc.invalidateQueries({ queryKey: keys.calendars });
      void qc.invalidateQueries({ queryKey: keys.events });
      toast.show({ message: owner && !holiday ? "Calendar deleted." : "Calendar removed." });
      onClose();
    } catch (err) {
      toast.error(err);
    }
  };

  const canExport = !holiday && c.role !== "freebusy";
  const canRemove = !(owner && c.is_default);
  return (
    <Modal
      title={owner && !holiday ? "Settings and sharing" : "Calendar settings"}
      onClose={onClose}
      className="cal-settings"
      footer={
        <>
          {canRemove && (
            <button className="btn danger cal-remove" onClick={() => void remove()}>
              <Trash2 size={16} />
              {owner && !holiday ? "Delete calendar" : "Remove calendar"}
            </button>
          )}
          <span className="spacer" />
          <button className="btn primary" onClick={onClose}>
            Done
          </button>
        </>
      }
    >
      {owner && !holiday ? (
        <form
          className="dialog-form cal-section"
          onSubmit={(e) => {
            e.preventDefault();
            if (dirty && name.trim()) void save({ name: name.trim(), description: description.trim() }, "Calendar saved.");
          }}
        >
          <label className="field">
            <span>Name</span>
            <input value={name} maxLength={100} onChange={(e) => setName(e.target.value)} />
          </label>
          <label className="field">
            <span>Description</span>
            <textarea rows={2} maxLength={1000} value={description} onChange={(e) => setDescription(e.target.value)} />
          </label>
          {dirty && (
            <div className="cal-save">
              <button type="submit" className="btn primary small" disabled={saving || !name.trim()}>
                Save
              </button>
              <button
                type="button"
                className="btn small"
                onClick={() => {
                  setName(c.name);
                  setDescription(c.description);
                }}
              >
                Cancel
              </button>
            </div>
          )}
        </form>
      ) : (
        <div className="cal-section">
          <h3 className="cal-settings-name">{calendarName(c)}</h3>
          <p className="muted">
            {holiday
              ? "Public holidays. Holiday calendars can't be changed or shared."
              : `Shared by ${c.owner_name ? `${c.owner_name} (${c.owner_email})` : c.owner_email}. You can ${roleLabels[c.role as CalendarShare["role"]].toLowerCase()}.`}
          </p>
          {c.description && <p className="cal-desc">{c.description}</p>}
        </div>
      )}
      <div className="cal-section">
        <ColorPicker value={c.color} onChange={(color) => void save({ color })} />
      </div>
      {owner && !holiday && <Sharing calendar={c} />}
      {(canExport || c.can_edit) && (
        <section className="cal-section" aria-labelledby="io-head">
          <h3 id="io-head">Import and export</h3>
          <div className="cal-io">
            {c.can_edit && (
              <button className="btn outline" onClick={() => cal.open({ kind: "import", calendar: c })}>
                <Upload size={16} />
                Import events
              </button>
            )}
            {canExport && (
              <a className="btn outline" href={calendarExportURL(c.id)} download>
                <Download size={16} />
                Export (.ics)
              </a>
            )}
          </div>
        </section>
      )}
    </Modal>
  );
}

function ImportEvents({ calendar, onClose }: { calendar?: Calendar; onClose: () => void }) {
  const cal = useCalendar();
  const qc = useQueryClient();
  const toast = useToast();
  const options = writableCalendars(cal.calendars);
  const [target, setTarget] = useState(calendar?.id ?? options[0]?.id ?? 0);
  const [file, setFile] = useState<File | null>(null);
  const [saving, setSaving] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!file || !target || saving) return;
    setSaving(true);
    try {
      const r = await api.importCalendar(target, file);
      cal.setHidden(target, false);
      void qc.invalidateQueries({ queryKey: keys.events });
      const parts = [`${r.added} added`];
      if (r.updated) parts.push(`${r.updated} updated`);
      if (r.skipped) parts.push(`${r.skipped} skipped`);
      toast.show({ message: `Imported events: ${parts.join(", ")}.` });
      onClose();
    } catch (err) {
      toast.error(err);
      setSaving(false);
    }
  };
  return (
    <Modal
      title="Import events"
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" form="import-form" className="btn primary" disabled={!file || !target || saving}>
            {saving ? "Importing…" : "Import"}
          </button>
        </>
      }
    >
      <form id="import-form" className="dialog-form" onSubmit={(e) => void submit(e)}>
        <p className="dialog-message">Add the events of an iCalendar (.ics) file, such as one exported from another calendar app.</p>
        <label className="field">
          <span>File</span>
          <input
            type="file"
            accept=".ics,.ical,.ifb,.icalendar,text/calendar"
            onChange={(e) => setFile(e.target.files?.[0] ?? null)}
          />
        </label>
        <label className="field">
          <span>Add to calendar</span>
          <select value={target} onChange={(e) => setTarget(Number(e.target.value))}>
            {options.map((c) => (
              <option key={c.id} value={c.id}>
                {calendarName(c)}
              </option>
            ))}
          </select>
        </label>
      </form>
    </Modal>
  );
}

export function CalendarDialogs({ dialog, onClose }: { dialog: CalendarDialog; onClose: () => void }) {
  switch (dialog.kind) {
    case "create-calendar":
      return <CreateCalendar onClose={onClose} />;
    case "holidays":
      return <HolidayPicker onClose={onClose} />;
    case "calendar-settings":
      return <CalendarSettings key={dialog.calendar.id} calendar={dialog.calendar} onClose={onClose} />;
    case "import":
      return <ImportEvents calendar={dialog.calendar} onClose={onClose} />;
  }
}
