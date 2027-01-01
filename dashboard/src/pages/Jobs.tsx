import { useState } from 'react';
import { Link, useNavigate, useParams, useSearchParams } from 'react-router';
import { call, useAct, useGet, useList, type Attempt, type Job, type Results, type Stage, type Task, type TaskDetail } from '../api.ts';
import { useMe } from '../App.tsx';
import { Bars, Parts } from '../charts.tsx';
import { useI18n } from '../i18n/index.tsx';
import { Badge, Card, Choice, ConfirmButton, Empty, Facts, Failure, Field, Json, Loaded, Page, Status, Table } from '../ui.tsx';
import { AttemptRows } from './Queue.tsx';

const order = ['succeeded', 'running', 'leased', 'queued', 'blocked', 'failed', 'skipped', 'cancelled'];

/** All tasks of a job by status. */
export function totals(counts: Job['counts']): Record<string, number> {
  const out: Record<string, number> = {};
  for (const stage of Object.values(counts)) for (const [k, n] of Object.entries(stage)) out[k] = (out[k] ?? 0) + n;
  return out;
}

export function useParts() {
  const { code } = useI18n();
  return (counts: Record<string, number>) => {
    // A leased task is on its way to its node: for people it is running.
    const c = { ...counts, running: (counts.running ?? 0) + (counts.leased ?? 0), leased: 0 };
    return order.map((key) => ({ key, label: code('status', key), value: (c as Record<string, number>)[key] ?? 0 }));
  };
}

export function JobTable({ jobs }: { jobs: Job[] }) {
  const { t, code, time, duration, number, who } = useI18n();
  const parts = useParts();
  return (
    <Table label={t('nav.jobs')} head={[t('common.name'), t('common.status'), t('jobs.progress'), t('jobs.priority'), t('jobs.submitted'), t('jobs.duration')]}>
      {jobs.map((j) => (
        <tr key={j.id}>
          <td className="name"><Link to={`/jobs/${j.id}`}>{j.name}</Link><span className="hint">{code('mode', j.mode)} · {t('jobs.items', { n: number(j.itemCount) })} · {code('class', j.classification)}</span></td>
          <td><Status value={j.status} /></td>
          <td className="progress"><Parts parts={parts(totals(j.counts))} label={j.name} /></td>
          <td className="num">{j.priority}</td>
          <td>{time(j.createdAt)}<span className="hint">{who(j.submittedBy)}</span></td>
          <td className="num">{j.startedAt && j.finishedAt ? duration(+new Date(j.finishedAt) - +new Date(j.startedAt)) : '–'}</td>
        </tr>
      ))}
    </Table>
  );
}

export function JobsPage() {
  const { t } = useI18n();
  const { operator } = useMe();
  const choices: [string, string][] = [['', t('common.all')], ['queued,running', t('jobs.open')], ['succeeded', t('status.succeeded')], ['partial,failed', t('jobs.problems')], ['cancelled', t('status.cancelled')]];
  // The status is in the address, so that another page can link to the open or the failed jobs.
  const [address, setAddress] = useSearchParams();
  const asked = address.get('status') ?? '';
  const status = choices.some(([v]) => v === asked) ? asked : '';
  const [search, setSearch] = useState('');
  const [pages, setPages] = useState({ status, after: [] as string[] });
  const after = pages.status === status ? pages.after : [];
  const setAfter = (list: string[]) => setPages({ status, after: list });
  const size = 25;
  const jobs = useList<Job>(`/jobs?limit=${size}&status=${status}&search=${encodeURIComponent(search)}&after=${after.at(-1) ?? ''}`);
  return (
    <Page title={t('nav.jobs')} actions={operator && <Link className="button primary" to="/jobs/new">{t('jobs.new')}</Link>}>
      <div className="filters">
        <Choice label={t('common.status')} value={status} onChange={(v) => { setAddress(v ? { status: v } : {}, { replace: true }); setAfter([]); }} options={choices} />
        <input type="search" aria-label={t('jobs.search')} placeholder={t('jobs.search')} value={search} onChange={(e) => { setSearch(e.target.value); setAfter([]); }} />
      </div>
      <Loaded query={{ data: jobs.items, error: jobs.error }} empty={t('jobs.empty')}>{(list) => <JobTable jobs={list} />}</Loaded>
      <Pager first={after.length === 0} last={(jobs.items?.length ?? 0) < size} onBack={() => setAfter(after.slice(0, -1))} onNext={() => setAfter([...after, jobs.items!.at(-1)!.id])} />
    </Page>
  );
}

export function Pager({ first, last, onBack, onNext }: { first: boolean; last: boolean; onBack: () => void; onNext: () => void }) {
  const { t } = useI18n();
  if (first && last) return null;
  return (
    <div className="pager">
      <button type="button" disabled={first} onClick={onBack}>{t('common.previous')}</button>
      <button type="button" disabled={last} onClick={onNext}>{t('common.next')}</button>
    </div>
  );
}

export function JobPage() {
  const { id } = useParams();
  const job = useGet<Job>(`/jobs/${id}`);
  return <Loaded query={job}>{(j) => <JobDetails key={j.id} job={j} />}</Loaded>;
}

function JobDetails({ job: j }: { job: Job }) {
  const { t, code, number, time, duration, who } = useI18n();
  const { operator } = useMe();
  const go = useNavigate();
  const parts = useParts();
  const act = useAct((what: string) => call('POST', `/jobs/${j.id}/${what}`));
  const drop = useAct(() => call('DELETE', `/jobs/${j.id}`), () => void go('/jobs'));
  const [view, setView] = useState<'results' | 'tasks' | 'definition'>('results');
  const open = j.status === 'queued' || j.status === 'running';
  const s = j.summary;
  const took = j.startedAt && j.finishedAt ? +new Date(j.finishedAt) - +new Date(j.startedAt) : null;
  const byNode = Object.entries(s?.byNode ?? {}).sort((a, b) => b[1] - a[1]);
  return (
    <Page title={j.name} back={{ to: '/jobs', label: t('nav.jobs') }}
      actions={operator && (open
        ? <ConfirmButton label={t('jobs.cancel')} text={t('jobs.cancel_text')} onYes={() => act.mutate('cancel')} />
        : (
          <>
            {j.status !== 'succeeded' && <button type="button" onClick={() => act.mutate('retry')}>{t('jobs.retry')}</button>}
            <ConfirmButton label={t('common.delete')} text={t('jobs.delete_text')} onYes={() => drop.mutate()} />
          </>
        ))}>
      <Failure error={act.error ?? drop.error} />
      <div className="state-line"><Status value={j.status} />{s?.mock && <Badge tone="warning">{t('jobs.mock')}</Badge>}</div>
      <div className="grid">
        <Card title={t('jobs.progress')} wide>
          {j.stages.map((st) => (
            <div className="stage" key={st.name}>
              <div>
                <strong>{j.mode === 'batch' ? st.workload : st.name}</strong>
                <span className="hint">{j.mode === 'pipeline' && `${st.workload} · `}{st.dependsOn?.length ? t('jobs.after', { stages: st.dependsOn.join(', ') }) : st.version}{st.scope === 'job' && ` · ${t('jobs.scope_job')}`}</span>
              </div>
              <Parts parts={parts(j.counts[st.name] ?? {})} label={st.name} />
            </div>
          ))}
        </Card>
        <Card title={t('jobs.facts')}>
          <Facts items={[
            [t('common.type'), code('mode', j.mode)], [t('jobs.item_count'), number(j.itemCount)], [t('jobs.priority'), j.priority], [t('jobs.classification'), code('class', j.classification)],
            [t('jobs.external'), j.allowExternalProviders ? t('common.yes') : t('common.no')], [t('jobs.discard'), j.discardInputs ? t('common.yes') : t('common.no')],
            [t('jobs.submitted'), `${time(j.createdAt)} · ${who(j.submittedBy)}`], [t('jobs.started'), j.startedAt && time(j.startedAt)], [t('jobs.finished'), j.finishedAt && time(j.finishedAt)],
            [t('jobs.duration'), took !== null && duration(took)], [t('jobs.work'), s && duration(s.workMs)], [t('jobs.attempts'), s && number(s.attempts)], [t('jobs.lost'), s && number(s.lost)],
            [t('jobs.tokens'), s && s.inputTokens + s.outputTokens > 0 && `${number(s.inputTokens)} + ${number(s.outputTokens)}`],
          ]} />
        </Card>
        <Card>
          {byNode.length > 0 ? <Bars title={t('jobs.by_node')} items={byNode.map(([label, value]) => ({ label, value }))} format={(n) => number(n)} />
            : <NowOn job={j} />}
          {!!Object.keys(s?.labels ?? {}).length && <Bars title={t('jobs.by_label')} items={Object.entries(s!.labels!).sort((a, b) => b[1] - a[1]).map(([label, value]) => ({ label, value }))} format={(n) => number(n)} />}
        </Card>
      </div>
      <div className="filters">
        <Choice label={t('jobs.view')} value={view} onChange={setView} options={[['results', t('jobs.results')], ['tasks', t('jobs.tasks')], ['definition', t('jobs.definition')]]} />
      </div>
      {view === 'results' && <ResultList job={j} />}
      {view === 'tasks' && <TaskList job={j} />}
      {view === 'definition' && <Card><Json value={j.stages} /></Card>}
    </Page>
  );
}

/** Where an open job is being worked on now. */
function NowOn({ job }: { job: Job }) {
  const { t, number } = useI18n();
  const running = useList<Task>(`/jobs/${job.id}/tasks?status=running&limit=200`, 3000);
  const by: Record<string, number> = {};
  for (const x of running.items ?? []) if (x.nodeName) by[x.nodeName] = (by[x.nodeName] ?? 0) + 1;
  const list = Object.entries(by).sort((a, b) => a[0].localeCompare(b[0]));
  return list.length ? <Bars title={t('jobs.now_on')} items={list.map(([label, value]) => ({ label, value }))} format={(n) => number(n)} /> : <><h2>{t('jobs.now_on')}</h2><Empty>{t('jobs.nowhere')}</Empty></>;
}

function StageChoice({ stages, value, onChange }: { stages: Stage[]; value: string; onChange: (v: string) => void }) {
  const { t } = useI18n();
  if (stages.length < 2) return null;
  return <Choice label={t('jobs.stage')} value={value} onChange={onChange} options={[['', t('jobs.last_stage')], ...stages.map((s): [string, string] => [s.name, s.name])]} />;
}

/** The short form of a result: its text, label or first fields. */
export function brief(result: unknown): string {
  if (result === null || result === undefined) return '';
  if (typeof result !== 'object') return String(result);
  const r = result as Record<string, unknown>;
  for (const k of ['summary', 'translation', 'label', 'text']) if (typeof r[k] === 'string') return r[k];
  return JSON.stringify(result);
}

function ResultList({ job }: { job: Job }) {
  const { t, code } = useI18n();
  const [stage, setStage] = useState('');
  const [offset, setOffset] = useState(0);
  const size = 25;
  const results = useGet<Results>(`/jobs/${job.id}/results?limit=${size}&offset=${offset}&stage=${stage}`);
  return (
    <Card title={t('jobs.results')} side={<a href={`/api/v1/jobs/${job.id}/results?format=jsonl&stage=${stage}`} download={`${job.name}.jsonl`}>{t('jobs.download')}</a>}>
      <StageChoice stages={job.stages} value={stage} onChange={(v) => { setStage(v); setOffset(0); }} />
      <Loaded query={results}>
        {(r) => (r.items.length === 0 ? <Empty>{t('jobs.no_results')}</Empty> : (
          <>
            <ul className="results">
              {r.items.map((x) => (
                <li key={`${x.stage}-${x.itemIndex}`}>
                  <details open={x.itemIndex === null}>
                    <summary>
                      <strong>{x.itemId ?? t('jobs.whole')}</strong> <Status value={x.status} />
                      <span className="brief">{x.errorCode ? code('failure', x.errorCode) : brief(x.result).slice(0, 200)}</span>
                      <span className="hint">{x.nodeName}{x.model && ` · ${x.model}`}</span>
                    </summary>
                    {x.errorMessage && <p>{x.errorMessage}</p>}
                    {x.result !== null && <Json value={x.result} />}
                  </details>
                </li>
              ))}
            </ul>
            <Pager first={offset === 0} last={r.nextOffset === null} onBack={() => setOffset(Math.max(0, offset - size))} onNext={() => setOffset(r.nextOffset ?? 0)} />
          </>
        ))}
      </Loaded>
    </Card>
  );
}

function TaskList({ job }: { job: Job }) {
  const { t, code, number } = useI18n();
  const [status, setStatus] = useState('');
  const [offset, setOffset] = useState(0);
  const [selected, setSelected] = useState<string | null>(null);
  const size = 50;
  const tasks = useList<Task>(`/jobs/${job.id}/tasks?limit=${size}&offset=${offset}&status=${status}`);
  return (
    <Card title={t('jobs.tasks')}>
      <Field label={t('common.status')}>
        {(id) => <select id={id} value={status} onChange={(e) => { setStatus(e.target.value); setOffset(0); }}><option value="">{t('common.all')}</option>{order.map((o) => <option key={o} value={o}>{code('status', o)}</option>)}</select>}
      </Field>
      <Loaded query={{ data: tasks.items, error: tasks.error }} empty={t('jobs.no_tasks')}>
        {(list) => (
          <Table label={t('jobs.tasks')} head={[t('jobs.item'), t('jobs.stage'), t('common.status'), t('nodes.node'), t('jobs.attempts'), t('common.reason')]}>
            {list.map((x) => (
              <tr key={x.id}>
                <td><button type="button" className="link" onClick={() => setSelected(x.id)}>{x.itemId ?? t('jobs.whole')}</button></td>
                <td>{x.stage}</td><td><Status value={x.status} /></td><td>{x.nodeName ?? '–'}</td><td className="num">{number(x.attempts)}</td><td>{x.errorCode && code('failure', x.errorCode)}</td>
              </tr>
            ))}
          </Table>
        )}
      </Loaded>
      <Pager first={offset === 0} last={(tasks.items?.length ?? 0) < size} onBack={() => setOffset(offset - size)} onNext={() => setOffset(offset + size)} />
      {selected && <TaskView id={selected} />}
    </Card>
  );
}

function TaskView({ id }: { id: string }) {
  const { t, code } = useI18n();
  const task = useGet<TaskDetail>(`/tasks/${id}`);
  return (
    <section className="detail" aria-live="polite">
      <Loaded query={task}>
        {(x) => (
          <>
            <h3>{x.itemId ?? t('jobs.whole')} · {x.stage}</h3>
            {x.waiting && Object.keys(x.waiting).length > 0 && (
              <><h4>{t('queue.why')}</h4><ul>{Object.entries(x.waiting as Record<string, string>).map(([n, r]) => <li key={n}>{n}: {code('reason', r)}</li>)}</ul></>
            )}
            {x.history.length > 0 && <AttemptRows list={x.history as Attempt[]} />}
            {x.input !== null && <><h4>{t('jobs.input')}</h4><Json value={x.input} /></>}
            {x.result !== null && <><h4>{t('jobs.result')}</h4><Json value={x.result} /></>}
          </>
        )}
      </Loaded>
    </section>
  );
}
