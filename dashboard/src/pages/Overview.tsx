import { Link } from 'react-router';
import { useGet, useList, type Job, type Metric, type Node, type Notification, type Overview } from '../api.ts';
import { Chart } from '../charts.tsx';
import { useI18n } from '../i18n/index.tsx';
import { Card, Empty, Loaded, Page, Tile } from '../ui.tsx';
import { JobTable } from './Jobs.tsx';
import { NoteText } from './Records.tsx';
import { Topology } from '../topology.tsx';

export function OverviewPage() {
  const { t, number, percent, size } = useI18n();
  const overview = useGet<Overview>('/overview');
  const nodes = useList<Node>('/nodes');
  const jobs = useList<Job>('/jobs?limit=6');
  const notes = useList<Notification>('/notifications?open=true&limit=5');
  const metrics = useList<Metric>('/cluster/metrics?hours=24', 30_000);
  const m = metrics.items ?? [];
  return (
    <Page title={t('nav.overview')}>
      <Loaded query={overview}>
        {({ nodes: n, resources: r, tasks, jobs: j }) => (
          <div className="tiles">
            <Tile label={t('overview.nodes')} value={`${number(n.online)} / ${number(n.total)}`} note={t('overview.accepting', { n: n.accepting })} to="/nodes" />
            <Tile label={t('overview.cpu')} value={number(r.cpuCores)} note={t('overview.cpu_note', { p: percent(r.cpuPercent) })} />
            <Tile label={t('overview.memory')} value={size(r.memoryAvailableMb)} note={t('overview.memory_note', { total: size(r.memoryTotalMb) })} />
            <Tile label={t('overview.gpus')} value={number(r.gpus)} note={r.gpuMemoryMb ? t('overview.gpu_note', { size: size(r.gpuMemoryMb) }) : t('overview.gpu_none')} />
            <Tile label={t('overview.running')} value={`${number(tasks.running)} / ${number(r.slots)}`} note={t('overview.running_note')} to="/queue" />
            <Tile label={t('overview.queued')} value={number(tasks.queued + tasks.blocked)} note={t('overview.jobs_open', { n: j.open })} to="/queue" />
          </div>
        )}
      </Loaded>
      <div className="grid">
        <Card title={t('overview.topology')} wide>
          <Loaded query={{ data: nodes.items, error: nodes.error }}>{(list) => <Topology nodes={list} />}</Loaded>
        </Card>
        <Card>
          <Chart title={t('overview.cpu_chart')} at={m.map((x) => x.at)} series={[{ label: t('metric.cpu'), slot: 1, values: m.map((x) => x.cpuPercent) }]} max={100} format={percent} />
        </Card>
        <Card>
          <Chart title={t('overview.memory_chart')} at={m.map((x) => x.at)} series={[{ label: t('metric.memory'), slot: 3, values: m.map((x) => x.memoryUsedMb) }]}
            max={Math.max(1, ...m.map((x) => x.memoryTotalMb))} format={size} />
        </Card>
        <Card title={t('overview.latest_jobs')} side={<Link to="/jobs">{t('common.all')}</Link>} wide>
          <Loaded query={{ data: jobs.items, error: jobs.error }} empty={t('jobs.empty')}>{(list) => <JobTable jobs={list} />}</Loaded>
        </Card>
        <Card title={t('nav.notifications')} side={<Link to="/notifications">{t('common.all')}</Link>} wide>
          <Loaded query={{ data: notes.items, error: notes.error }}>
            {(list) => (list.length ? <ul className="notes">{list.map((n) => <li key={n.id}><NoteText note={n} /></li>)}</ul> : <Empty>{t('notifications.none')}</Empty>)}
          </Loaded>
        </Card>
      </div>
    </Page>
  );
}
