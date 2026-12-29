import { useEffect, useState, type FormEvent } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ShieldCheck, Trash2 } from "lucide-react";
import { api } from "../api";
import type { Quarantined, SpamFilter, SpamSettings } from "../types";
import { formatBytes, fullDate, plural } from "../util";
import { EmptyState, Spinner } from "./common";
import { useDialogs } from "./Dialog";
import { useToast } from "./Toasts";

const filterKey = ["spam-filter"] as const;
const settingsKey = ["admin", "spam"] as const;
const quarantineKey = ["admin", "quarantine"] as const;

/** The user's own spam filter, which learns from what they report. */
export function SpamFilterSection() {
  const q = useQuery({ queryKey: filterKey, queryFn: api.spamFilter });
  const qc = useQueryClient();
  const toast = useToast();
  const dialogs = useDialogs();
  const [busy, setBusy] = useState(false);

  const run = async (action: () => Promise<SpamFilter>, done: string) => {
    setBusy(true);
    try {
      qc.setQueryData(filterKey, await action());
      toast.show({ message: done });
    } catch (err) {
      toast.error(err);
    } finally {
      setBusy(false);
    }
  };

  const reset = async () => {
    const ok = await dialogs.confirm({
      title: "Reset your spam filter?",
      message: "It forgets everything it learned from your mail. No messages are moved or deleted.",
      confirmLabel: "Reset",
      danger: true,
    });
    if (ok) await run(api.resetSpamFilter, "Your spam filter was reset.");
  };

  return (
    <>
      <h2>Spam filter</h2>
      <p className="muted">
        It learns which words are typical of spam when you report messages or move them to Spam, and what good mail looks like when you move messages
        out of Spam.
      </p>
      {q.isPending ? (
        <Spinner />
      ) : q.isError ? (
        <div className="error-text">{q.error.message}</div>
      ) : (
        <>
          {!q.data.enabled && <p className="muted">An administrator has turned spam scoring off for this server.</p>}
          <p>
            Learned from {plural(q.data.spam, "spam message")} and {plural(q.data.ham, "good message")}.{" "}
            {q.data.ready
              ? "Your filter is active."
              : `It becomes active after ${q.data.required} of each; until then only the general spam checks apply.`}
          </p>
          <div className="settings-foot">
            <button className="btn" disabled={busy} onClick={() => void run(api.trainSpamFilter, "Your spam filter learned from your mail.")}>
              Learn from my mail
            </button>
            <button className="btn" disabled={busy || q.data.spam + q.data.ham === 0} onClick={() => void reset()}>
              Reset
            </button>
          </div>
        </>
      )}
    </>
  );
}

export function SpamAdminTab() {
  return (
    <div className="settings-section">
      <h2>Spam</h2>
      <SpamSettingsForm />
      <h2>Quarantine</h2>
      <QuarantineList />
    </div>
  );
}

function SpamSettingsForm() {
  const q = useQuery({ queryKey: settingsKey, queryFn: api.admin.spam });
  const qc = useQueryClient();
  const toast = useToast();
  const [form, setForm] = useState<SpamSettings | null>(null);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (q.data) setForm(q.data);
  }, [q.data]);

  if (q.isError) return <div className="error-text">{q.error.message}</div>;
  if (!form) return <Spinner />;

  const save = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      qc.setQueryData(settingsKey, await api.admin.setSpam(form));
      toast.show({ message: "Spam settings saved." });
    } catch (err) {
      toast.error(err);
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="form" onSubmit={(e) => void save(e)}>
      <p className="muted">
        Incoming mail gets points for typical signs of spam, for blocklisted senders and from each user's own filter. Failed sender checks (SPF, DKIM
        and DMARC) send mail to Spam regardless of these settings.
      </p>
      <label className="check">
        <input type="checkbox" checked={form.enabled} onChange={(e) => setForm({ ...form, enabled: e.target.checked })} />
        Score incoming mail
      </label>
      <label className="field">
        <span>Points at which mail goes to Spam</span>
        <input
          type="number"
          min={1}
          max={20}
          step={0.5}
          required
          disabled={!form.enabled}
          value={form.threshold || ""}
          onChange={(e) => setForm({ ...form, threshold: Number(e.target.value) })}
        />
        <small className="muted">From 1 to 20. A lower number catches more spam, but also more good mail. The default is 5.</small>
      </label>
      <div className="settings-foot">
        <button className="btn primary" disabled={busy}>
          Save
        </button>
      </div>
    </form>
  );
}

function QuarantineList() {
  const q = useQuery({ queryKey: quarantineKey, queryFn: api.admin.quarantine, refetchInterval: 30_000 });
  const qc = useQueryClient();
  const toast = useToast();
  const dialogs = useDialogs();

  const act = async (m: Quarantined, release: boolean) => {
    const ok = await dialogs.confirm(
      release
        ? {
            title: "Deliver this message?",
            message: `The virus scanner found ${m.virus} in it. Deliver it only if you are sure that this is a mistake.`,
            confirmLabel: "Deliver",
            danger: true,
          }
        : { title: "Delete this message?", message: "It is deleted for good. The recipients aren't told.", confirmLabel: "Delete", danger: true },
    );
    if (!ok) return;
    try {
      await (release ? api.admin.releaseQuarantined(m.id) : api.admin.deleteQuarantined(m.id));
      toast.show({ message: release ? "The message is being delivered." : "The message was deleted." });
    } catch (err) {
      toast.error(err);
    }
    void qc.invalidateQueries({ queryKey: quarantineKey });
  };

  if (q.isPending) return <Spinner />;
  if (q.isError) return <div className="error-text">{q.error.message}</div>;
  return (
    <>
      <p className="muted">
        {q.data.scanner
          ? "Incoming messages with viruses are kept here instead of being delivered, and deleted after 30 days."
          : "No virus scanner is set up, so mail isn't checked for viruses. Connect ClamAV with the clamd-addr option of the server."}
      </p>
      {q.data.messages.length === 0 ? (
        q.data.scanner && <EmptyState icon={<ShieldCheck size={48} strokeWidth={1} />} title="Nothing in quarantine" />
      ) : (
        <table className="table queue-table">
          <thead>
            <tr>
              <th>Message</th>
              <th>Recipients</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {q.data.messages.map((m) => (
              <tr key={m.id}>
                <td>
                  <div className="ellipsis">
                    <span className="badge status-error">{m.virus}</span> {m.subject || <span className="muted">(no subject)</span>}
                  </div>
                  <div className="muted small">
                    From {m.from || m.mail_from || "<>"} via {m.remote || "unknown"} · {formatBytes(m.size)} · {fullDate(m.created_at)}
                  </div>
                </td>
                <td>{m.recipients.join(", ")}</td>
                <td className="row-actions">
                  <button className="btn small" onClick={() => void act(m, true)}>
                    Deliver
                  </button>
                  <button className="icon-btn small" title="Delete" aria-label="Delete from quarantine" onClick={() => void act(m, false)}>
                    <Trash2 size={16} />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </>
  );
}
