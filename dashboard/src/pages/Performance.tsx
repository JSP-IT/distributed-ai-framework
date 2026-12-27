import { useState } from 'react';
import { Link } from 'react-router';
import { useGet, useList, type Metric, type Stats } from '../api.ts';
import { Bars, Chart } from '../charts.tsx';
import { useI18n } from '../i18n/index.tsx';
import { Card, Choice, Empty, Loaded, Page, Table } from '../ui.tsx';

export function PerformancePage() {
  const { t, number, percent, duration } = useI18n();
  const [hours, setHours] = useState<'1' | '24' | '168' | '720'>('24');
  const stats = useGet<Stats>(`/stats?hours=${hours}`, 30_000);
  const metrics = useList<Metric>(`/cluster/metrics?hours=${hours}`, 30_000).items ?? [];
  const days = Number(hours) > 48;
  const at = metrics.map((m) => m.at);
  return (
    <Page title={t('nav.performance')}>
      <div className="filters">
        <Choice label={t('common.period')} value={hours} onChange={setHours} options={[['1', t('period.hour')], ['24', t('period.day')], ['168', t('period.week')], ['720', t('period.month')]]} />
      </div>
      <Loaded query={stats}>
        {(s) => (
          <div className="grid">
            <Card wide>
              <Chart kind="bars" title={t('performance.throughput')} at={s.throughput.map((p) => p.at)} days={days} format={(v) => number(v, 1)}
                series={[
                  { label: t('status.succeeded'), slot: 1, values: s.throughput.map((p) => p.succeeded) },
                  { label: t('status.failed'), slot: 'critical', values: s.throughput.map((p) => p.failed) },
                  { label: t('performance.lost'), slot: 'warning', values: s.throughput.map((p) => p.lost) },
                ]} />
            </Card>
            <Card><Chart title={t('overview.cpu_chart')} at={at} days={days} max={100} format={percent} series={[{ label: t('metric.cpu'), slot: 1, values: metrics.map((m) => m.cpuPercent) }]} /></Card>
            <Card><Chart title={t('nodes.running_tasks')} at={at} days={days} format={(v) => number(v, 1)} series={[{ label: t('nodes.running_tasks'), slot: 2, values: metrics.map((m) => m.runningTasks) }]} /></Card>
            <Card wide>{s.nodes.length ? <Bars title={t('performance.by_node')} items={s.nodes.map((n) => ({ label: n.nodeName, value: n.succeeded }))} format={(n) => number(n)} /> : <Empty>{t('chart.empty')}</Empty>}</Card>
            <Card title={t('performance.nodes')} wide>
              <Table label={t('performance.nodes')} head={[t('nodes.node'), t('status.succeeded'), t('status.failed'), t('performance.lost'), t('performance.average'), t('performance.busy')]}>
                {s.nodes.map((n) => (
                  <tr key={n.nodeId}><td><Link to={`/nodes/${n.nodeId}`}>{n.nodeName}</Link></td><td className="num">{number(n.succeeded)}</td><td className="num">{number(n.failed)}</td><td className="num">{number(n.lost)}</td><td className="num">{duration(n.averageMs)}</td><td className="num">{duration(n.busyMs)}</td></tr>
                ))}
              </Table>
            </Card>
            <Card title={t('performance.workloads')} wide>
              <Table label={t('performance.workloads')} head={[t('workloads.workload'), t('status.succeeded'), t('status.failed'), t('performance.average'), t('performance.p95'), t('performance.wait'), t('jobs.tokens')]}>
                {s.workloads.map((w) => (
                  <tr key={w.workload}><td>{w.workload}</td><td className="num">{number(w.succeeded)}</td><td className="num">{number(w.failed)}</td><td className="num">{duration(w.averageMs)}</td><td className="num">{duration(w.p95Ms)}</td><td className="num">{duration(w.waitMs)}</td><td className="num">{number(w.inputTokens + w.outputTokens)}</td></tr>
                ))}
              </Table>
              <p className="hint">{t('performance.note')}</p>
            </Card>
          </div>
        )}
      </Loaded>
    </Page>
  );
}
