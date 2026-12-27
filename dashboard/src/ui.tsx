import { useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { Link } from 'react-router';
import { ApiError } from './api.ts';
import { useI18n } from './i18n/index.tsx';
import type { Key } from './i18n/en.ts';

export type Tone = 'good' | 'warning' | 'critical' | 'busy' | 'quiet';

// The shape tells the same as the colour.
const marks: Record<Tone, ReactNode> = {
  good: <path d="M3.5 8.5l3 3 6-7" />,
  warning: <path d="M8 3v6M8 12v.5" />,
  critical: <path d="M4 4l8 8M12 4l-8 8" />,
  busy: <path d="M8 4v4l3 2" />,
  quiet: <path d="M4 8h8" />,
};

export function Badge({ tone, children }: { tone: Tone; children: ReactNode }) {
  return (
    <span className={`badge ${tone}`}>
      <svg viewBox="0 0 16 16" aria-hidden="true">{marks[tone]}</svg>
      {children}
    </span>
  );
}

const tones: Record<string, Tone> = {
  succeeded: 'good', approved: 'good', active: 'good', healthy: 'good',
  running: 'busy', leased: 'busy', queued: 'quiet', blocked: 'quiet', pending: 'warning', draft: 'warning',
  partial: 'warning', skipped: 'warning', lost: 'warning', released: 'quiet', rejected: 'quiet', cancelled: 'quiet', disabled: 'quiet', revoked: 'quiet',
  failed: 'critical', timed_out: 'critical', critical: 'critical', warning: 'warning', error: 'critical', info: 'busy',
};

export function Status({ value }: { value: string }) {
  const { code } = useI18n();
  return <Badge tone={tones[value] ?? 'quiet'}>{code('status', value)}</Badge>;
}

export function Page({ title, children, actions, back }: { title: string; children: ReactNode; actions?: ReactNode; back?: { to: string; label: string } }) {
  const { t } = useI18n();
  useEffect(() => {
    document.title = `${title} – ${t('app.name')}`;
  }, [title, t]);
  return (
    <>
      <header className="page-head">
        <div>
          {back && <Link className="back" to={back.to}>← {back.label}</Link>}
          <h1>{title}</h1>
        </div>
        {actions && <div className="actions">{actions}</div>}
      </header>
      {children}
    </>
  );
}

export function Card({ title, children, side, wide }: { title?: string; children: ReactNode; side?: ReactNode; wide?: boolean }) {
  return (
    <section className={wide ? 'card wide' : 'card'}>
      {title && (
        <div className="card-head">
          <h2>{title}</h2>
          {side}
        </div>
      )}
      {children}
    </section>
  );
}

export function Tile({ label, value, note, to }: { label: string; value: ReactNode; note?: ReactNode; to?: string }) {
  const body = (
    <>
      <span className="tile-label">{label}</span>
      <span className="tile-value">{value}</span>
      <span className="tile-note">{note}</span>
    </>
  );
  return to ? <Link className="tile" to={to}>{body}</Link> : <div className="tile">{body}</div>;
}

export function useErrorText() {
  const { t, lang } = useI18n();
  return (e: unknown) => {
    if (!(e instanceof ApiError)) return t('error.unknown');
    if (e.status === 0) return t('error.offline');
    const known = `error.${e.code}` as Key;
    const text = t(known in codes ? known : 'error.unknown');
    // Details come from the controller in English; they say exactly what is wrong.
    if (known in codes) return e.code === 'invalid' ? `${text} ${e.message}` : text;
    return lang === 'en' ? e.message : `${text} (${e.message})`;
  };
}
const codes = {
  'error.login': 1, 'error.too_many_attempts': 1, 'error.forbidden': 1, 'error.not_found': 1, 'error.invalid': 1, 'error.exists': 1,
  'error.last_admin': 1, 'error.decided': 1, 'error.job_finished': 1, 'error.job_open': 1, 'error.classification': 1,
  'error.local_login_off': 1, 'error.managed_elsewhere': 1, 'error.no_access': 1, 'error.no_email': 1, 'error.email_taken': 1, 'error.disabled': 1,
  'error.sign_in_failed': 1, 'error.sign_in_expired': 1, 'error.sign_in_unavailable': 1,
};

export function Failure({ error }: { error: unknown }) {
  const text = useErrorText();
  return error ? <p className="message critical" role="alert">{text(error)}</p> : null;
}

/** Shows what a request gave: the content, a failure, or that it is still on its way. */
export function Loaded<T>({ query, children, empty }: { query: { data: T | undefined; error: unknown }; children: (d: T) => ReactNode; empty?: string | false }) {
  const { t } = useI18n();
  if (query.data === undefined) return query.error ? <Failure error={query.error} /> : <p className="quiet-text" role="status">{t('common.loading')}</p>;
  if (empty && Array.isArray(query.data) && query.data.length === 0) return <Empty>{empty}</Empty>;
  return <>{query.error ? <Failure error={query.error} /> : null}{children(query.data)}</>;
}

export const Empty = ({ children }: { children: ReactNode }) => <p className="empty">{children}</p>;

export function Table({ head, children, label }: { head: ReactNode[]; children: ReactNode; label: string }) {
  return (
    <div className="table-wrap" tabIndex={0} role="region" aria-label={label}>
      <table>
        <thead>
          <tr>{head.map((h, i) => <th key={i} scope="col">{h}</th>)}</tr>
        </thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: (id: string) => ReactNode }) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {children(id)}
      {hint && <span className="hint">{hint}</span>}
    </div>
  );
}

export function Check({ label, checked, onChange, hint, disabled }: { label: string; checked: boolean; onChange: (v: boolean) => void; hint?: string; disabled?: boolean }) {
  return (
    <label className="check">
      <input type="checkbox" checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span>{label}{hint && <span className="hint">{hint}</span>}</span>
    </label>
  );
}

export function Choice<T extends string>({ value, onChange, options, label }: { value: T; onChange: (v: T) => void; options: [T, string][]; label: string }) {
  return (
    <div className="choice" role="group" aria-label={label}>
      {options.map(([v, text]) => (
        <button key={v} type="button" aria-pressed={v === value} onClick={() => onChange(v)}>{text}</button>
      ))}
    </div>
  );
}

/** Asks before something that cannot be undone. */
export function Confirm({ text, action, onDone, danger = true }: { text: string; action: string; onDone: (yes: boolean) => void; danger?: boolean }) {
  const { t } = useI18n();
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => ref.current?.showModal?.(), []);
  return (
    <dialog ref={ref} onCancel={() => onDone(false)} aria-label={action}>
      <p>{text}</p>
      <div className="actions">
        <button type="button" autoFocus onClick={() => onDone(false)}>{t('common.cancel')}</button>
        <button type="button" className={danger ? 'danger' : 'primary'} onClick={() => onDone(true)}>{action}</button>
      </div>
    </dialog>
  );
}

export function ConfirmButton({ label, text, onYes, danger = true, disabled }: { label: string; text: string; onYes: () => void; danger?: boolean; disabled?: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <button type="button" disabled={disabled} className={danger ? 'danger-quiet' : ''} onClick={() => setOpen(true)}>{label}</button>
      {open && <Confirm text={text} action={label} danger={danger} onDone={(yes) => { setOpen(false); if (yes) onYes(); }} />}
    </>
  );
}

/** A secret that is shown once. */
export function Secret({ value, note }: { value: string; note: string }) {
  const { t } = useI18n();
  const [copied, setCopied] = useState(false);
  return (
    <div className="message good" role="status">
      <p>{note}</p>
      <code className="secret">{value}</code>
      <button type="button" onClick={() => void navigator.clipboard.writeText(value).then(() => setCopied(true))}>{copied ? t('common.copied') : t('common.copy')}</button>
    </div>
  );
}

export const Json = ({ value }: { value: unknown }) => <pre className="json" tabIndex={0}>{typeof value === 'string' ? value : JSON.stringify(value, null, 2)}</pre>;

export function Facts({ items }: { items: [string, ReactNode][] }) {
  return (
    <dl className="facts">
      {items.filter(([, v]) => v !== null && v !== undefined && v !== false && v !== '').map(([k, v]) => (
        <div key={k}><dt>{k}</dt><dd>{v}</dd></div>
      ))}
    </dl>
  );
}
