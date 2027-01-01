import { useState, type FormEvent, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Plus } from "lucide-react";
import { api } from "../api";
import { useSession } from "../session";
import type { AppPassword, TwoFactorSetup } from "../types";
import { fullDate, plural, relativeTime } from "../util";
import { CopyButton, Spinner } from "./common";
import { Modal, useDialogs } from "./Dialog";
import { useToast } from "./Toasts";

const twoFactorKey = ["two-factor"] as const;
const appPasswordsKey = ["app-passwords"] as const;

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function PasswordField({ value, onChange, autoFocus }: { value: string; onChange: (v: string) => void; autoFocus?: boolean }) {
  return (
    <label className="field">
      <span>Current password</span>
      <input
        type="password"
        autoComplete="current-password"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        autoFocus={autoFocus}
        required
      />
    </label>
  );
}

function CodeField({ value, onChange, label, autoFocus }: { value: string; onChange: (v: string) => void; label: string; autoFocus?: boolean }) {
  return (
    <label className="field">
      <span>{label}</span>
      <input
        value={value}
        onChange={(e) => onChange(e.target.value)}
        autoComplete="one-time-code"
        autoCapitalize="off"
        spellCheck={false}
        maxLength={32}
        autoFocus={autoFocus}
        required
      />
    </label>
  );
}

/** A dialog with a form that keeps the error of a failed attempt in view. */
function FormModal({
  title,
  submitLabel,
  danger,
  onClose,
  onSubmit,
  children,
}: {
  title: string;
  submitLabel: string;
  danger?: boolean;
  onClose: () => void;
  onSubmit: () => Promise<void>;
  children: ReactNode;
}) {
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      await onSubmit();
    } catch (err) {
      setError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal
      title={title}
      onClose={onClose}
      footer={
        <>
          <button className="btn" type="button" onClick={onClose}>
            Cancel
          </button>
          <button className={danger ? "btn danger" : "btn primary"} type="submit" form="confirm-form" disabled={busy}>
            {submitLabel}
          </button>
        </>
      }
    >
      <form id="confirm-form" className="stack" onSubmit={submit}>
        {children}
        {error && (
          <div className="error-text" role="alert">
            {error}
          </div>
        )}
      </form>
    </Modal>
  );
}

function RecoveryCodes({ codes, onClose }: { codes: string[]; onClose: () => void }) {
  return (
    <Modal
      title="Save your recovery codes"
      onClose={onClose}
      footer={
        <button className="btn primary" type="button" onClick={onClose}>
          I saved them
        </button>
      }
    >
      <div className="stack">
        <p>
          If you lose your phone, sign in with one of these codes instead. Each works once. Keep them somewhere safe; they aren't shown again.
        </p>
        <ul className="recovery-codes" aria-label="Recovery codes">
          {codes.map((c) => (
            <li key={c}>
              <code>{c}</code>
            </li>
          ))}
        </ul>
        <div>
          Copy all <CopyButton text={codes.join("\n")} label="all recovery codes" />
        </div>
      </div>
    </Modal>
  );
}

function SetupDialog({ onClose, onEnabled }: { onClose: () => void; onEnabled: (codes: string[]) => void }) {
  const [password, setPassword] = useState("");
  const [setup, setSetup] = useState<TwoFactorSetup | null>(null);
  const [code, setCode] = useState("");
  if (!setup) {
    return (
      <FormModal
        key="password"
        title="Turn on two-factor authentication"
        submitLabel="Continue"
        onClose={onClose}
        onSubmit={async () => setSetup(await api.setupTwoFactor(password))}
      >
        <p>You'll need an authenticator app on your phone, such as Google Authenticator, Aegis or 1Password.</p>
        <PasswordField value={password} onChange={setPassword} autoFocus />
      </FormModal>
    );
  }
  return (
    <FormModal
      key="code"
      title="Turn on two-factor authentication"
      submitLabel="Turn on"
      onClose={onClose}
      onSubmit={async () => onEnabled((await api.enableTwoFactor(code.trim())).recovery_codes)}
    >
      <p>Scan this code with your authenticator app, then enter the 6 digits it shows.</p>
      <img className="totp-qr" src={setup.qr} alt="QR code for the authenticator app" />
      <div className="muted small">
        Can't scan it? Enter this key: <code className="totp-secret">{setup.secret}</code> <CopyButton text={setup.secret} label="the key" />
      </div>
      <CodeField label="6-digit code" value={code} onChange={setCode} autoFocus />
      <p className="muted small">
        Webmail is signed out in your other browsers, and mail apps that use your main password stop working until you give them an app password.
      </p>
    </FormModal>
  );
}

/** Turns two-factor authentication on and off and replaces recovery codes. */
export function TwoFactorSection() {
  const { user, setUser } = useSession();
  const q = useQuery({ queryKey: twoFactorKey, queryFn: api.twoFactor });
  const qc = useQueryClient();
  const toast = useToast();
  const [dialog, setDialog] = useState<"setup" | "disable" | "codes" | null>(null);
  const [codes, setCodes] = useState<string[] | null>(null);
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");

  const open = (d: "setup" | "disable" | "codes") => {
    setPassword("");
    setCode("");
    setDialog(d);
  };
  const changed = (enabled: boolean) => {
    setDialog(null);
    setUser({ ...user, two_factor: enabled });
    void qc.invalidateQueries({ queryKey: twoFactorKey });
    void qc.invalidateQueries({ queryKey: ["sessions"] });
  };
  const showCodes = (list: string[]) => {
    setCodes(list);
    changed(true);
  };

  return (
    <>
      <h2>Two-factor authentication</h2>
      <p className="muted">
        Asks for a code from your phone as well as your password when you sign in to webmail, so a stolen password isn't enough.
      </p>
      {q.isPending ? (
        <Spinner />
      ) : q.isError ? (
        <div className="error-text">{q.error.message}</div>
      ) : q.data.enabled ? (
        <div className="stack small-gap">
          <div>
            <span className="badge status-ok">On</span> {plural(q.data.recovery_codes, "recovery code")} left
          </div>
          {q.data.recovery_codes < 3 && <p className="banner warn">You're running out of recovery codes. Create new ones.</p>}
          <div className="inline-form">
            <button className="btn" onClick={() => open("codes")}>
              New recovery codes
            </button>
            <button className="btn" onClick={() => open("disable")}>
              Turn off
            </button>
          </div>
        </div>
      ) : (
        <button className="btn primary" onClick={() => open("setup")}>
          Turn on
        </button>
      )}
      {dialog === "setup" && <SetupDialog onClose={() => setDialog(null)} onEnabled={showCodes} />}
      {dialog === "codes" && (
        <FormModal
          title="Create new recovery codes?"
          submitLabel="Create codes"
          onClose={() => setDialog(null)}
          onSubmit={async () => showCodes((await api.newRecoveryCodes(password, code.trim())).recovery_codes)}
        >
          <p>Your old recovery codes stop working.</p>
          <PasswordField value={password} onChange={setPassword} autoFocus />
          <CodeField label="Authentication code" value={code} onChange={setCode} />
        </FormModal>
      )}
      {dialog === "disable" && (
        <FormModal
          title="Turn off two-factor authentication?"
          submitLabel="Turn off"
          danger
          onClose={() => setDialog(null)}
          onSubmit={async () => {
            await api.disableTwoFactor(password, code.trim());
            changed(false);
            toast.show({ message: "Two-factor authentication is off." });
          }}
        >
          <p>Your password alone will be enough to sign in. App passwords keep working.</p>
          <PasswordField value={password} onChange={setPassword} autoFocus />
          <CodeField label="Authentication or recovery code" value={code} onChange={setCode} />
        </FormModal>
      )}
      {codes && <RecoveryCodes codes={codes} onClose={() => setCodes(null)} />}
    </>
  );
}

/** Lists the passwords made for mail and calendar apps. */
export function AppPasswordsSection() {
  const q = useQuery({ queryKey: appPasswordsKey, queryFn: api.appPasswords });
  const qc = useQueryClient();
  const toast = useToast();
  const dialogs = useDialogs();
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [created, setCreated] = useState<{ name: string; secret: string } | null>(null);
  const refresh = () => void qc.invalidateQueries({ queryKey: appPasswordsKey });

  const revoke = async (p: AppPassword) => {
    const ok = await dialogs.confirm({
      title: `Revoke “${p.name}”?`,
      message: "The app that uses this password is disconnected and can't sign in again.",
      confirmLabel: "Revoke",
      danger: true,
    });
    if (!ok) return;
    try {
      await api.revokeAppPassword(p.id);
      toast.show({ message: `“${p.name}” was revoked.` });
    } catch (err) {
      toast.error(err);
    }
    refresh();
  };

  return (
    <>
      <h2>App passwords</h2>
      <p className="muted">
        A separate password for each mail, calendar or contacts app. You can revoke one without affecting the others. Changing your main password
        revokes them all.
      </p>
      {q.isPending ? (
        <Spinner />
      ) : q.isError ? (
        <div className="error-text">{q.error.message}</div>
      ) : (
        q.data.length > 0 && (
          <table className="table">
            <tbody>
              {q.data.map((p) => (
                <tr key={p.id}>
                  <td>
                    <div>{p.name}</div>
                    <div className="muted small">
                      Created {fullDate(p.created_at)} · {p.last_used_at ? `last used ${relativeTime(p.last_used_at) || fullDate(p.last_used_at)}` : "never used"}
                    </div>
                  </td>
                  <td className="row-actions">
                    <button className="btn small" aria-label={`Revoke ${p.name}`} onClick={() => void revoke(p)}>
                      Revoke
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )
      )}
      <button
        className="btn"
        onClick={() => {
          setName("");
          setPassword("");
          setCreating(true);
        }}
      >
        <Plus size={16} /> Create app password
      </button>
      {creating && (
        <FormModal
          title="Create app password"
          submitLabel="Create"
          onClose={() => setCreating(false)}
          onSubmit={async () => {
            const res = await api.createAppPassword(name.trim(), password);
            setCreating(false);
            setCreated({ name: res.app_password.name, secret: res.secret });
            refresh();
          }}
        >
          <label className="field">
            <span>Name</span>
            <input value={name} onChange={(e) => setName(e.target.value)} maxLength={100} placeholder="For example, iPhone" autoFocus required />
          </label>
          <PasswordField value={password} onChange={setPassword} />
        </FormModal>
      )}
      {created && (
        <Modal
          title={`Password for “${created.name}”`}
          onClose={() => setCreated(null)}
          footer={
            <button className="btn primary" type="button" onClick={() => setCreated(null)}>
              Done
            </button>
          }
        >
          <div className="stack">
            <p>Enter this in the app instead of your main password. It isn't shown again.</p>
            <div>
              <code className="app-password">{created.secret}</code> <CopyButton text={created.secret} label="the app password" />
            </div>
          </div>
        </Modal>
      )}
    </>
  );
}
