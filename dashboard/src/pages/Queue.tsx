import { useState } from 'react';
import { Link } from 'react-router';
import { useList, type Attempt, type QueueEntry } from '../api.ts';
import { useI18n } from '../i18n/index.tsx';
import { Choice, Loaded, Page, Status, Table } from '../ui.tsx';
import { Pager } from './Jobs.tsx';

export function QueuePage() {
  const { t, code, number, time } = useI18n();
  const queue = useList<QueueEntry>('/queue', 3000);
  return (
    <Page title={t('nav.queue')}>
      <p className="quiet-text">{t('queue.note')}</p>
      <Loaded query={{ data: queue.items, error: queue.error }} empty={t('queue.empty')}>
        {(list) => (
          <Table label={t('nav.queue')} head={[t('jobs.job'), t('jobs.stage'), t('jobs.priority'), t('queue.waiting'), t('queue.oldest'), t('queue.why')]}>
            {list.map((q) => (
              <tr key={q.jobId + q.stage}>
                <td><Link to={`/jobs/${q.jobId}`}>{q.jobName}</Link></td>
                <td>{q.stage}<span className="hint">{q.workload}</span></td>
                <td className="num">{q.priority}</td><td className="num">{number(q.waiting)}</td><td>{time(q.oldest)}</td>
                <td>
                  {q.nodes === 0 ? t('queue.no_nodes') : Object.keys(q.reasons).length === 0 ? t('queue.next') : (
                    <ul className="reasons">{Object.entries(q.reasons).map(([r, n]) => <li key={r}>{t('queue.on_nodes', { reason: code('reason', r), n })}</li>)}</ul>
                  )}
                </td>
              </tr>
            ))}
          </Table>
        )}
      </Loaded>
    </Page>
  );
}

export function AttemptRows({ list }: { list: Attempt[] }) {
  const { t, code, time, duration, number } = useI18n();
  return (
    <Table label={t('nav.history')} head={[t('jobs.job'), t('nodes.node'), t('history.try'), t('common.status'), t('history.began'), t('jobs.duration'), t('models.model')]}>
      {list.map((a) => (
        <tr key={a.id}>
          <td><Link to={`/jobs/${a.jobId}`}>{a.jobName}</Link><span className="hint">{a.workload}</span></td>
          <td><Link to={`/nodes/${a.nodeId}`}>{a.nodeName}</Link></td>
          <td className="num">{a.number}</td>
          <td><Status value={a.status} />{a.errorCode && <span className="hint">{code('failure', a.errorCode)}</span>}</td>
          <td>{time(a.startedAt ?? a.leasedAt)}</td>
          <td className="num">{a.startedAt && a.finishedAt ? duration(+new Date(a.finishedAt) - +new Date(a.startedAt)) : '–'}</td>
          <td>{a.metrics?.model || '–'}{a.metrics?.peakMemoryMb ? <span className="hint">{t('history.memory', { n: number(a.metrics.peakMemoryMb) })}</span> : null}</td>
        </tr>
      ))}
    </Table>
  );
}

export function HistoryPage() {
  const { t } = useI18n();
  const [status, setStatus] = useState('');
  const [before, setBefore] = useState<string[]>([]);
  const size = 50;
  const attempts = useList<Attempt>(`/attempts?limit=${size}&status=${status}&before=${before.at(-1) ?? ''}`);
  return (
    <Page title={t('nav.history')}>
      <p className="quiet-text">{t('history.note')}</p>
      <div className="filters">
        <Choice label={t('common.status')} value={status} onChange={(v) => { setStatus(v); setBefore([]); }}
          options={[['', t('common.all')], ['succeeded', t('status.succeeded')], ['failed', t('status.failed')], ['timed_out', t('status.timed_out')], ['lost', t('status.lost')], ['rejected', t('status.rejected')], ['released', t('status.released')]]} />
      </div>
      <Loaded query={{ data: attempts.items, error: attempts.error }} empty={t('history.empty')}>{(list) => <AttemptRows list={list} />}</Loaded>
      <Pager first={before.length === 0} last={(attempts.items?.length ?? 0) < size} onBack={() => setBefore(before.slice(0, -1))} onNext={() => setBefore([...before, attempts.items!.at(-1)!.id])} />
    </Page>
  );
}
