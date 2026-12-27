import { useState, type FormEvent } from 'react';
import { Link, useParams } from 'react-router';
import { call, useAct, useGet, useList, type Attempt, type Metric, type Node, type NodePolicy } from '../api.ts';
import { useMe } from '../App.tsx';
import { Chart, Meter } from '../charts.tsx';
import { useI18n } from '../i18n/index.tsx';
import { nodeState } from '../topology.tsx';
import { Badge, Card, Check, Choice, ConfirmButton, Empty, Facts, Failure, Field, Loaded, Page, Status, Table, type Tone } from '../ui.tsx';
import { AttemptRows } from './Queue.tsx';

const tone: Record<ReturnType<typeof nodeState>, Tone> = { offline: 'critical', working: 'busy', ready: 'good', refusing: 'warning' };

export function NodeBadge({ node }: { node: Node }) {
  const { t } = useI18n();
  const s = nodeState(node);
  return node.status === 'revoked' ? <Status value="revoked" /> : <Badge tone={tone[s]}>{t(`node_state.${s}`)}</Badge>;
}

export function NodesPage() {
  const { t, code, number, percent, size } = useI18n();
  const [revoked, setRevoked] = useState(false);
  const nodes = useList<Node>(`/nodes?revoked=${revoked}`);
  const { admin } = useMe();
  return (
    <Page title={t('nav.nodes')} actions={admin && <Link className="button primary" to="/enrollment">{t('nodes.add')}</Link>}>
      <div className="filters"><Check label={t('nodes.show_revoked')} checked={revoked} onChange={setRevoked} /></div>
      <Loaded query={{ data: nodes.items, error: nodes.error }} empty={t('nodes.empty')}>
        {(list) => (
          <Table label={t('nav.nodes')} head={[t('common.name'), t('common.status'), t('metric.cpu'), t('metric.memory'), t('nodes.gpu'), t('nodes.tasks'), t('metric.latency'), t('nodes.system')]}>
            {list.map((n) => {
              const s = n.nodeStatus;
              const c = n.capabilities;
              const total = c.memoryTotalMb ?? 0;
              const used = total - (s?.memoryAvailableMb ?? 0);
              return (
                <tr key={n.id}>
                  <td><Link to={`/nodes/${n.id}`}>{n.name}</Link></td>
                  <td>
                    <NodeBadge node={n} />
                    {n.connected && !!s?.reasons?.length && <span className="hint">{s.reasons.map((r) => code('reason', r)).join(', ')}</span>}
                  </td>
                  <td className="with-meter">{n.connected ? <>{percent(s?.cpuPercent ?? 0)}<Meter value={s?.cpuPercent ?? 0} max={100} label={t('metric.cpu')} /></> : '–'}</td>
                  <td className="with-meter">{n.connected ? <>{size(used)} / {size(total)}<Meter value={used} max={total} label={t('metric.memory')} /></> : size(total)}</td>
                  <td>{c.gpus?.length ? c.gpus.map((g) => g.model).join(', ') : t('nodes.gpu_none')}</td>
                  <td className="num">{number(n.runningTasks)} / {number(n.limits?.maxConcurrentTasks ?? 0)}</td>
                  <td className="num">{n.connected && s?.latencyMs ? `${number(s.latencyMs, 1)} ms` : '–'}</td>
                  <td>{c.deviceModel || [c.os?.name, c.os?.version].filter(Boolean).join(' ')} <span className="hint">{c.cpu?.arch}</span></td>
                </tr>
              );
            })}
          </Table>
        )}
      </Loaded>
    </Page>
  );
}

export function NodePage() {
  const { id } = useParams();
  const { t } = useI18n();
  const node = useGet<Node>(`/nodes/${id}`);
  return <Loaded query={node}>{(n) => <NodeDetails key={n.id} node={n} title={n.name || t('nav.nodes')} />}</Loaded>;
}

function NodeDetails({ node: n, title }: { node: Node; title: string }) {
  const i18n = useI18n();
  const { t, code, number, percent, size, time, who } = i18n;
  const { admin, operator } = useMe();
  const [hours, setHours] = useState<'1' | '24' | '168'>('24');
  const metrics = useList<Metric>(`/nodes/${n.id}/metrics?hours=${hours}`, 15_000).items ?? [];
  const attempts = useList<Attempt>(`/attempts?node=${n.id}&limit=15`);
  const act = useAct((what: string) => call('POST', `/nodes/${n.id}/${what}`));
  const s = n.nodeStatus;
  const c = n.capabilities;
  const active = n.status === 'active';
  const at = metrics.map((m) => m.at);
  const hot = metrics.some((m) => m.temperatureC != null);
  const days = hours === '168';
  return (
    <Page title={title} back={{ to: '/nodes', label: t('nav.nodes') }}
      actions={active && operator && (
        <>
          {n.policy.paused || n.policy.emergencyStop
            ? <button type="button" className="primary" onClick={() => act.mutate('resume')}>{t('nodes.resume')}</button>
            : <button type="button" onClick={() => act.mutate('pause')}>{t('nodes.pause')}</button>}
          <ConfirmButton label={t('nodes.stop')} text={t('nodes.stop_text', { name: n.name })} onYes={() => act.mutate('stop')} />
          {admin && <ConfirmButton label={t('nodes.revoke')} text={t('nodes.revoke_text', { name: n.name })} onYes={() => act.mutate('revoke')} />}
        </>
      )}>
      <Failure error={act.error} />
      <div className="state-line">
        <NodeBadge node={n} />
        {n.connected && s?.reasons?.map((r) => <Badge key={r} tone="warning">{code('reason', r)}</Badge>)}
        {n.connected && s?.health && s.health !== 'healthy' && <Badge tone={s.health === 'critical' ? 'critical' : 'warning'}>{t('nodes.health')}: {(s.healthNotes ?? []).map((x) => code('reason', x)).join(', ')}</Badge>}
        {!n.connected && active && <span className="quiet-text">{t('nodes.last_seen', { time: time(n.lastSeenAt) })}</span>}
      </div>
      <div className="grid">
        <Card title={t('nodes.hardware')}>
          <Facts items={[
            [t('nodes.device'), c.deviceModel],
            [t('nodes.system'), [c.os?.name, c.os?.version].filter(Boolean).join(' ')],
            [t('nodes.kernel'), c.os?.kernel],
            [t('nodes.processor'), `${c.cpu?.model || c.cpu?.arch || '–'} (${c.cpu?.arch}, ${t('nodes.cores', { n: c.cpu?.logicalCores ?? 0 })})`],
            [t('metric.memory'), `${size(c.memoryTotalMb ?? 0)}${n.connected ? ` · ${t('nodes.available', { size: size(s?.memoryAvailableMb ?? 0) })}` : ''}`],
            [t('nodes.storage'), n.connected ? t('nodes.available', { size: size(s?.storageAvailableMb ?? 0) }) : size(c.storageTotalMb ?? 0)],
            [t('nodes.gpu'), c.gpus?.length ? c.gpus.map((g) => `${g.model}${g.unifiedMemory ? ` (${t('nodes.shared_memory')})` : g.memoryMb ? ` (${size(g.memoryMb)})` : ''}`).join(', ') : code('detection', c.gpuDetection || 'not_detected')],
            [t('nodes.npu'), c.npus?.length ? c.npus.join(', ') : code('detection', c.npuDetection || 'not_detected')],
            [t('metric.temperature'), s?.temperatureC != null && n.connected ? `${number(s.temperatureC)} °C` : null],
            [t('nodes.battery'), s?.batteryPercent != null && n.connected ? `${percent(s.batteryPercent)}${s.onBattery ? ` · ${t('nodes.on_battery')}` : ''}` : null],
            [t('nodes.network_today'), n.connected ? size(s?.networkMbToday ?? 0) : null],
          ]} />
        </Card>
        <Card title={t('nodes.limits')}>
          <p className="quiet-text">{t('nodes.limits_note')}</p>
          <Facts items={[
            [t('limit.maxConcurrentTasks'), number(n.limits?.maxConcurrentTasks ?? 0)],
            [t('limit.maxCpuPercent'), percent(n.limits?.maxCpuPercent ?? 0)],
            [t('limit.maxMemoryMb'), size(n.limits?.maxMemoryMb ?? 0)],
            [t('limit.allowGpu'), n.limits?.allowGpu ? t('common.yes') : t('common.no')],
            [t('limit.idleOnly'), n.limits?.idleOnly ? t('common.yes') : t('common.no')],
            [t('limit.allowOnBattery'), n.limits?.allowOnBattery ? t('nodes.battery_above', { p: percent(n.limits.minBatteryPercent ?? 0) }) : t('common.no')],
            [t('limit.maxTemperatureC'), n.limits?.maxTemperatureC ? `${number(n.limits.maxTemperatureC)} °C` : t('common.unlimited')],
            [t('limit.maxNetworkMbPerDay'), n.limits?.maxNetworkMbPerDay ? size(n.limits.maxNetworkMbPerDay) : t('common.unlimited')],
            [t('limit.schedule'), n.limits?.schedule || t('nodes.always')],
            [t('limit.allowedCategories'), n.limits?.allowedCategories?.length ? n.limits.allowedCategories.map((x) => code('category', x)).join(', ') : t('common.all')],
            [t('limit.maxClassification'), code('class', n.limits?.maxClassification ?? 'internal')],
          ]} />
        </Card>
      </div>
      <div className="filters">
        <Choice label={t('common.period')} value={hours} onChange={setHours} options={[['1', t('period.hour')], ['24', t('period.day')], ['168', t('period.week')]]} />
      </div>
      <div className="grid">
        <Card><Chart title={t('metric.cpu')} at={at} days={days} max={100} format={percent} series={[{ label: t('metric.cpu'), slot: 1, values: metrics.map((m) => m.cpuPercent) }]} limit={n.limits?.maxCpuPercent && n.limits.maxCpuPercent < 100 ? { label: t('nodes.limit'), value: n.limits.maxCpuPercent } : undefined} /></Card>
        <Card><Chart title={t('metric.memory')} at={at} days={days} max={c.memoryTotalMb || undefined} format={size} series={[{ label: t('metric.memory'), slot: 3, values: metrics.map((m) => m.memoryUsedMb) }]} /></Card>
        <Card><Chart title={t('nodes.running_tasks')} at={at} days={days} format={(v) => number(v, 1)} series={[{ label: t('nodes.running_tasks'), slot: 2, values: metrics.map((m) => m.runningTasks) }]} /></Card>
        <Card>{hot
          ? <Chart title={t('metric.temperature')} at={at} days={days} format={(v) => `${number(v)} °C`} series={[{ label: t('metric.temperature'), slot: 2, values: metrics.map((m) => m.temperatureC) }]} />
          : <Chart title={t('metric.latency')} at={at} days={days} format={(v) => `${number(v, 1)} ms`} series={[{ label: t('metric.latency'), slot: 1, values: metrics.map((m) => m.latencyMs) }]} />}</Card>
      </div>
      <div className="grid">
        <Card title={t('nodes.runtimes')} wide>
          {c.runtimes?.length ? (
            <Table label={t('nodes.runtimes')} head={[t('common.name'), t('common.type'), t('common.status'), t('limit.maxClassification'), t('nav.models')]}>
              {c.runtimes.map((r) => (
                <tr key={r.id}>
                  <td>{r.id}</td>
                  <td>{code('provider', r.type)}{r.external && <Badge tone="warning">{t('models.external')}</Badge>}</td>
                  <td>{r.healthy ? <Badge tone="good">{t('models.works')}</Badge> : <><Badge tone="critical">{t('models.broken')}</Badge><span className="hint">{r.error}</span></>}</td>
                  <td>{code('class', r.maxClassification)}</td>
                  <td>{r.models?.map((m) => m.name).join(', ')}</td>
                </tr>
              ))}
            </Table>
          ) : <Empty>{t('nodes.no_runtimes')}</Empty>}
        </Card>
        {admin && active && <PolicyForm node={n} />}
        <Card title={t('nodes.membership')}>
          <Facts items={[
            [t('nodes.enrolled'), time(n.enrolledAt)], [t('nodes.consent'), n.consentBy], [t('nodes.approved_by'), who(n.approvedBy)],
            [t('nodes.certificate'), time(n.certificateExpiresAt)], [t('nodes.isolation'), code('isolation', c.isolation ?? '')], [t('nodes.mode'), code('mode', c.mode ?? '')],
            [t('nodes.agent'), c.agentVersion], [t('nodes.handlers'), c.handlers?.map((h) => `${h.name}@${h.version}`).join(', ')],
            [t('nodes.labels'), Object.entries(n.labels).map(([k, v]) => `${k}=${v}`).join(', ')], [t('nodes.revoked_at'), n.revokedAt ? time(n.revokedAt) : null],
          ]} />
        </Card>
        <Card title={t('nav.history')} wide>
          <Loaded query={{ data: attempts.items, error: attempts.error }} empty={t('history.empty')}>{(list) => <AttemptRows list={list} />}</Loaded>
        </Card>
      </div>
    </Page>
  );
}

const numbers = [['maxConcurrentTasks', 0, 1000], ['maxCpuPercent', 1, 100], ['maxMemoryMb', 0, 16_777_216], ['maxTemperatureC', 0, 120], ['maxNetworkMbPerDay', 0, 10_000_000], ['minBatteryPercent', 0, 100]] as const;
const switches = ['allowGpu', 'idleOnly', 'allowOnBattery'] as const;
const categories = ['language', 'documents', 'embeddings', 'combine'] as const;
export const classes = ['public', 'internal', 'confidential', 'restricted'] as const;
const days = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const;

function PolicyForm({ node }: { node: Node }) {
  const { t, code } = useI18n();
  const [name, setName] = useState(node.name);
  const [labels, setLabels] = useState(Object.entries(node.labels).filter(([k, v]) => node.capabilities.labels?.[k] !== v).map(([k, v]) => `${k}=${v}`).join(', '));
  const [p, setP] = useState<NodePolicy>(node.policy);
  const save = useAct(() =>
    call('PATCH', `/nodes/${node.id}`, {
      name,
      labels: Object.fromEntries(labels.split(',').map((x) => x.trim()).filter(Boolean).map((x) => { const [k, ...v] = x.split('='); return [k!.trim(), v.join('=').trim()]; })),
      // The switches of the page's head have their own state; this form must not undo them.
      policy: { ...p, paused: node.policy.paused, emergencyStop: node.policy.emergencyStop },
    }),
  );
  const set = (change: Partial<NodePolicy>) => setP({ ...p, ...change });
  const w = p.schedule?.[0];
  const window = (change: Partial<NonNullable<typeof w>>) => set({ schedule: [{ days: [], from: '18:00', to: '07:00', ...w, ...change }] });
  return (
    <Card title={t('policy.title')} wide>
      <p className="quiet-text">{t('policy.note')}</p>
      <form onSubmit={(e: FormEvent) => { e.preventDefault(); save.mutate(); }}>
        <div className="fields">
          <Field label={t('common.name')}>{(id) => <input id={id} required value={name} onChange={(e) => setName(e.target.value)} />}</Field>
          <Field label={t('nodes.labels')} hint={t('policy.labels_hint')}>{(id) => <input id={id} value={labels} onChange={(e) => setLabels(e.target.value)} />}</Field>
          {numbers.map(([k, min, max]) => (
            <Field key={k} label={t(`limit.${k}`)}>
              {(id) => <input id={id} type="number" min={min} max={max} placeholder={t('policy.owner')} value={p[k] ?? ''} onChange={(e) => set({ [k]: e.target.value === '' ? undefined : Number(e.target.value) })} />}
            </Field>
          ))}
          {switches.map((k) => (
            <Field key={k} label={t(`limit.${k}`)}>
              {(id) => (
                <select id={id} value={p[k] === undefined ? '' : String(p[k])} onChange={(e) => set({ [k]: e.target.value === '' ? undefined : e.target.value === 'true' })}>
                  <option value="">{t('policy.owner')}</option><option value="true">{t('common.yes')}</option><option value="false">{t('common.no')}</option>
                </select>
              )}
            </Field>
          ))}
          <Field label={t('limit.maxClassification')} hint={t('policy.class_hint')}>
            {(id) => <select id={id} value={p.maxClassification ?? 'internal'} onChange={(e) => set({ maxClassification: e.target.value as NodePolicy['maxClassification'] })}>{classes.map((x) => <option key={x} value={x}>{code('class', x)}</option>)}</select>}
          </Field>
        </div>
        <fieldset>
          <legend>{t('limit.allowedCategories')}</legend>
          <p className="hint">{t('policy.categories_hint')}</p>
          <div className="checks">
            {categories.map((x) => (
              <Check key={x} label={code('category', x)} checked={p.allowedCategories?.includes(x) ?? false}
                onChange={(on) => { const next = categories.filter((k) => (k === x ? on : p.allowedCategories?.includes(k))); set({ allowedCategories: next.length ? next : undefined }); }} />
            ))}
          </div>
        </fieldset>
        <fieldset>
          <legend>{t('limit.schedule')}</legend>
          <Check label={t('policy.schedule_on')} checked={!!w} onChange={(on) => (on ? window({ days: ['mon', 'tue', 'wed', 'thu', 'fri'] }) : set({ schedule: undefined }))} />
          {w && (
            <>
              <div className="checks">{days.map((d) => <Check key={d} label={t(`day.${d}`)} checked={w.days.includes(d)} onChange={(on) => window({ days: days.filter((k) => (k === d ? on : w.days.includes(k))) })} />)}</div>
              <div className="fields">
                <Field label={t('policy.from')}>{(id) => <input id={id} type="time" required value={w.from} onChange={(e) => window({ from: e.target.value })} />}</Field>
                <Field label={t('policy.to')} hint={t('policy.to_hint')}>{(id) => <input id={id} type="time" required value={w.to} onChange={(e) => window({ to: e.target.value })} />}</Field>
              </div>
              {(p.schedule?.length ?? 0) > 1 && <p className="message warning">{t('policy.many_windows')}</p>}
            </>
          )}
        </fieldset>
        <Failure error={save.error} />
        {save.isSuccess && <p className="message good" role="status">{t('common.saved')}</p>}
        <button type="submit" className="primary" disabled={save.isPending}>{t('common.save')}</button>
      </form>
    </Card>
  );
}
