import { useState, type FormEvent } from 'react';
import { call, useAct, useList, type Enrollment, type EnrollmentToken } from '../api.ts';
import { useI18n } from '../i18n/index.tsx';
import { Card, ConfirmButton, Failure, Field, Loaded, Page, Secret, Status, Table } from '../ui.tsx';

export function EnrollmentPage() {
  const { t, time, size, who } = useI18n();
  const requests = useList<Enrollment>('/enrollment/requests');
  const tokens = useList<EnrollmentToken>('/enrollment/tokens');
  const [label, setLabel] = useState('');
  const [hours, setHours] = useState(24);
  const make = useAct(() => call<{ token: string }>('POST', '/enrollment/tokens', { label, expiresInHours: hours }), () => setLabel(''));
  const decide = useAct(({ id, what }: { id: string; what: 'approve' | 'reject' }) => call('POST', `/enrollment/requests/${id}/${what}`));
  const drop = useAct((id: string) => call('DELETE', `/enrollment/tokens/${id}`));
  const pending = requests.items?.filter((r) => r.status === 'pending');
  const decided = requests.items?.filter((r) => r.status !== 'pending') ?? [];
  const state = (k: EnrollmentToken) => (k.usedAt ? 'used' : k.revokedAt ? 'revoked' : new Date(k.expiresAt) < new Date() ? 'expired' : 'valid');
  return (
    <Page title={t('nav.enrollment')}>
      <Card title={t('enrollment.waiting')}>
        <Failure error={decide.error} />
        <Loaded query={{ data: pending, error: requests.error }} empty={t('enrollment.none')}>
          {(list) => (
            <ul className="requests">
              {list.map((r) => (
                <li key={r.id}>
                  <div>
                    <h3>{r.nodeName}</h3>
                    <p>{[r.capabilities.deviceModel || [r.capabilities.os?.name, r.capabilities.os?.version].filter(Boolean).join(' '), r.capabilities.cpu?.arch, size(r.capabilities.memoryTotalMb ?? 0), r.remoteAddress].filter(Boolean).join(' · ')}</p>
                    <p>{t('enrollment.consent', { by: r.consentBy, time: time(r.createdAt), label: r.tokenLabel })}</p>
                    <p className="hint">{t('enrollment.compare')}</p>
                    <code className="fingerprint">{r.keyFingerprint.match(/.{1,8}/g)?.join(' ')}</code>
                  </div>
                  <div className="actions">
                    <button type="button" className="primary" onClick={() => decide.mutate({ id: r.id, what: 'approve' })}>{t('enrollment.approve')}</button>
                    <ConfirmButton label={t('enrollment.reject')} text={t('enrollment.reject_text', { name: r.nodeName })} onYes={() => decide.mutate({ id: r.id, what: 'reject' })} />
                  </div>
                </li>
              ))}
            </ul>
          )}
        </Loaded>
      </Card>
      <div className="grid">
        <Card title={t('enrollment.new')}>
          <p className="quiet-text">{t('enrollment.new_note')}</p>
          <form onSubmit={(e: FormEvent) => { e.preventDefault(); make.mutate(); }}>
            <Field label={t('enrollment.label')} hint={t('enrollment.label_hint')}>{(id) => <input id={id} required maxLength={200} value={label} onChange={(e) => setLabel(e.target.value)} />}</Field>
            <Field label={t('enrollment.hours')}>{(id) => <input id={id} type="number" min={1} max={720} required value={hours} onChange={(e) => setHours(Number(e.target.value))} />}</Field>
            <Failure error={make.error} />
            <button type="submit" className="primary" disabled={make.isPending}>{t('enrollment.make')}</button>
          </form>
          {make.data && <Secret value={make.data.token} note={t('enrollment.token_note')} />}
        </Card>
        <Card title={t('enrollment.how')}>
          <ol className="steps">
            <li>{t('enrollment.step1')}</li>
            <li>{t('enrollment.step2')} <code>daf-agent init</code></li>
            <li>{t('enrollment.step3')} <code>daf-agent enroll</code></li>
            <li>{t('enrollment.step4')}</li>
          </ol>
          <p className="quiet-text">{t('enrollment.no_ports')}</p>
        </Card>
        <Card title={t('enrollment.tokens')} wide>
          <Failure error={drop.error} />
          <Loaded query={{ data: tokens.items, error: tokens.error }} empty={t('enrollment.no_tokens')}>
            {(list) => (
              <Table label={t('enrollment.tokens')} head={[t('enrollment.label'), t('common.status'), t('common.created'), t('enrollment.expires'), '']}>
                {list.map((k) => (
                  <tr key={k.id}>
                    <td>{k.label}</td><td>{t(`token.${state(k)}`)}</td><td>{time(k.createdAt)}<span className="hint">{who(k.createdBy)}</span></td><td>{time(k.expiresAt)}</td>
                    <td>{state(k) === 'valid' && <ConfirmButton label={t('common.revoke')} text={t('enrollment.revoke_text', { label: k.label })} onYes={() => drop.mutate(k.id)} />}</td>
                  </tr>
                ))}
              </Table>
            )}
          </Loaded>
        </Card>
        {decided.length > 0 && (
          <Card title={t('enrollment.decided')} wide>
            <Table label={t('enrollment.decided')} head={[t('nodes.node'), t('common.status'), t('enrollment.decided_by'), t('common.time')]}>
              {decided.slice(0, 20).map((r) => <tr key={r.id}><td>{r.nodeName}</td><td><Status value={r.status} /></td><td>{who(r.decidedBy)}</td><td>{time(r.decidedAt)}</td></tr>)}
            </Table>
          </Card>
        )}
      </div>
    </Page>
  );
}
