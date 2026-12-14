import { useEffect, useMemo, useState, type FormEvent } from "react";
import { Download, Lock } from "lucide-react";
import { api, ApiError } from "../api";
import type { SecureInfo, SecureMessage } from "../types";
import { displayName, formatBytes, fullDate } from "../util";
import { AuthCard } from "./Auth";
import { Spinner } from "./common";
import { MessageBody } from "./MessageBody";

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

function fromLine(m: SecureInfo): string {
  return m.from.name ? `${m.from.name} <${m.from.address}>` : m.from.address;
}

/** A download link for an attachment of an opened secure message. */
function AttachmentLink({ att }: { att: SecureMessage["attachments"][number] }) {
  const url = useMemo(() => {
    const bin = atob(att.data);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
    // Downloaded rather than shown, so that it never runs in this origin.
    return URL.createObjectURL(new Blob([bytes], { type: "application/octet-stream" }));
  }, [att.data]);
  useEffect(() => () => URL.revokeObjectURL(url), [url]);
  return (
    <a className="btn" href={url} download={att.filename}>
      <Download size={16} aria-hidden="true" /> {att.filename} <span className="muted">({formatBytes(att.size)})</span>
    </a>
  );
}

/**
 * The page at /secure/<token> where recipients of a secure message enter its
 * password and read it. It needs no account.
 */
export function SecureMessagePage({ token }: { token: string }) {
  const [info, setInfo] = useState<SecureInfo | null>(null);
  const [gone, setGone] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<SecureMessage | null>(null);

  useEffect(() => {
    document.title = "Secure message · TitoMail";
    api.secureInfo(token).then(setInfo, (err) =>
      setGone(
        err instanceof ApiError && err.status === 404
          ? "This secure message doesn't exist anymore. It may have expired or been revoked by the sender."
          : errorMessage(err),
      ),
    );
  }, [token]);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      setMsg(await api.openSecure(token, password));
      setPassword("");
    } catch (err) {
      if (err instanceof ApiError && (err.status === 404 || err.status === 410)) {
        setGone(err.status === 410 ? "The message was deleted after too many wrong passwords." : "This secure message doesn't exist anymore.");
      } else {
        setError(errorMessage(err));
      }
    } finally {
      setBusy(false);
    }
  };

  if (gone) {
    return (
      <AuthCard title="Secure message unavailable">
        <p className="muted">{gone}</p>
      </AuthCard>
    );
  }
  if (!info) return <Spinner label="Loading secure message…" />;
  if (!msg) {
    return (
      <AuthCard title="Secure message" subtitle={`${fromLine(info)} sent you an encrypted message.`}>
        <form className="stack" onSubmit={submit}>
          {info.subject && (
            <p className="secure-subject">
              <Lock size={16} aria-hidden="true" /> {info.subject}
            </p>
          )}
          <label className="field">
            <span>Password</span>
            <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="off" required autoFocus />
          </label>
          {info.hint && <p className="muted">Hint: {info.hint}</p>}
          {error && (
            <div className="error-text" role="alert">
              {error}
            </div>
          )}
          <button className="btn primary block" type="submit" disabled={busy}>
            {busy ? "Decrypting…" : "Open message"}
          </button>
          <p className="muted small">
            Ask {displayName(info.from)} for the password if you don't have it. Available until {fullDate(info.expires_at)}.
          </p>
        </form>
      </AuthCard>
    );
  }
  return (
    <main className="secure-page">
      <article className="secure-message">
        <p className="secure-badge">
          <Lock size={16} aria-hidden="true" /> Secure message · available until {fullDate(msg.expires_at)}
        </p>
        <h1>{msg.subject || "(no subject)"}</h1>
        <dl className="secure-meta">
          <dt>From</dt>
          <dd>{fromLine(msg)}</dd>
          {msg.to.length > 0 && (
            <>
              <dt>To</dt>
              <dd>{msg.to.map(displayName).join(", ")}</dd>
            </>
          )}
          {msg.cc.length > 0 && (
            <>
              <dt>Cc</dt>
              <dd>{msg.cc.map(displayName).join(", ")}</dd>
            </>
          )}
          <dt>Date</dt>
          <dd>{fullDate(msg.date)}</dd>
        </dl>
        <MessageBody document={msg.body.document} showQuotes />
        {msg.attachments.length > 0 && (
          <div className="secure-atts">
            {msg.attachments.map((a, i) => (
              <AttachmentLink key={i} att={a} />
            ))}
          </div>
        )}
        <p className="muted small">Replies sent by email are not encrypted. Reply to {msg.from.address} only with information that may travel by ordinary email.</p>
      </article>
    </main>
  );
}
