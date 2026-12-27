import { useState } from 'react';
import { Link } from 'react-router';
import { call, useAct, useList, type AuditEntry, type Notification } from '../api.ts';
import { useMe } from '../App.tsx';
import { useI18n } from '../i18n/index.tsx';
import type { Key } from '../i18n/en.ts';
import { Check, Failure, Loaded, Page, Status, Table } from '../ui.tsx';
import { Pager } from './Jobs.tsx';

export function NoteText({ note }: { note: Notification }) {
  const { t, time } = useI18n();
  const text = t(`note.${note.kind}` as Key, note.params as Record<string, string>);
  const to = note.kind === 'enrollment_waiting' ? '/enrollment' : note.jobId ? `/jobs/${note.jobId}` : note.nodeId ? `/nodes/${note.nodeId}` : null;
  return (
    <>
      <Status value={note.severity} />
      <span>{to ? <Link to={to}>{text}</Link> : text}</span>
      <time dateTime={note.createdAt}>{time(note.createdAt)}</time>
    </>
  );
}

export function NotificationsPage() {
  const { t, who } = useI18n();
  const { operator } = useMe();
  const [open, setOpen] = useState(true);
  const list = useList<Notification>(`/notifications?open=${open}&limit=100`);
  const one = useAct((id: string) => call('POST', `/notifications/${id}/acknowledge`));
  const all = useAct(() => call('POST', '/notifications/acknowledge'));
  return (
    <Page title={t('nav.notifications')} actions={operator && open && !!list.items?.length && <button type="button" onClick={() => all.mutate()}>{t('notifications.all')}</button>}>
      <div className="filters"><Check label={t('notifications.old')} checked={!open} onChange={(v) => setOpen(!v)} /></div>
      <Failure error={one.error ?? all.error} />
      <Loaded query={{ data: list.items, error: list.error }} empty={t('notifications.none')}>
        {(items) => (
          <ul className="notes card">
            {items.map((n) => (
              <li key={n.id}>
                <NoteText note={n} />
                {n.acknowledgedAt ? <span className="hint">{t('notifications.seen', { by: who(n.acknowledgedBy) })}</span> : operator && <button type="button" onClick={() => one.mutate(n.id)}>{t('notifications.one')}</button>}
              </li>
            ))}
          </ul>
        )}
      </Loaded>
    </Page>
  );
}

export function AuditPage() {
  const { t, time, who } = useI18n();
  const [action, setAction] = useState('');
  const [after, setAfter] = useState<string[]>([]);
  const size = 50;
  const list = useList<AuditEntry>(`/audit?limit=${size}&action=${encodeURIComponent(action)}&after=${after.at(-1) ?? ''}`);
  return (
    <Page title={t('nav.audit')}>
      <p className="quiet-text">{t('audit.note')}</p>
      <div className="filters"><input type="search" aria-label={t('audit.filter')} placeholder={t('audit.filter')} value={action} onChange={(e) => { setAction(e.target.value); setAfter([]); }} /></div>
      <Loaded query={{ data: list.items, error: list.error }} empty={t('audit.empty')}>
        {(items) => (
          <Table label={t('nav.audit')} head={[t('common.time'), t('audit.actor'), t('audit.action'), t('audit.target'), t('audit.detail')]}>
            {items.map((a) => (
              <tr key={a.id}>
                <td>{time(a.at)}</td><td>{who(a.actor)}<span className="hint">{a.address}</span></td><td><code>{a.action}</code></td><td className="wrap">{a.target}</td>
                <td className="wrap">{Object.entries(a.detail ?? {}).filter(([, v]) => v !== null).map(([k, v]) => `${k}: ${typeof v === 'object' ? JSON.stringify(v) : String(v)}`).join(', ')}</td>
              </tr>
            ))}
          </Table>
        )}
      </Loaded>
      <Pager first={after.length === 0} last={(list.items?.length ?? 0) < size} onBack={() => setAfter(after.slice(0, -1))} onNext={() => setAfter([...after, String(list.items!.at(-1)!.id)])} />
    </Page>
  );
}
