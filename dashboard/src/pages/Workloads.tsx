import { useState, type FormEvent } from 'react';
import { Link, useNavigate, useParams } from 'react-router';
import { call, useAct, useList, type Definition, type Workload } from '../api.ts';
import { useMe } from '../App.tsx';
import { useI18n } from '../i18n/index.tsx';
import { Card, ConfirmButton, Empty, Facts, Failure, Field, Json, Loaded, Page, Status, Table } from '../ui.tsx';

export const def = (w: Workload) => w.definition as Definition;

export function WorkloadsPage() {
  const { t, lang, code } = useI18n();
  const list = useList<Workload>('/workloads', 60_000);
  return (
    <Page title={t('nav.workloads')}>
      <p className="quiet-text">{t('workloads.note')}</p>
      <Loaded query={{ data: list.items, error: list.error }}>
        {(items) => (
          <Table label={t('nav.workloads')} head={[t('workloads.workload'), t('workloads.version'), t('common.status'), t('workloads.category'), t('models.model')]}>
            {items.map((w) => {
              const d = def(w);
              return (
                <tr key={`${d.name}@${d.version}`}>
                  <td><Link to={`/workloads/${d.name}/${d.version}`}>{d.title[lang]}</Link><span className="hint">{d.name}{!w.builtin && ` · ${t('workloads.custom')}`}</span></td>
                  <td>{d.version}</td><td><Status value={w.status} /></td><td>{code('category', d.category)}</td><td>{d.capability ? code('capability', d.capability) : t('workloads.no_model')}</td>
                </tr>
              );
            })}
          </Table>
        )}
      </Loaded>
    </Page>
  );
}

export function WorkloadPage() {
  const { name, version } = useParams();
  const { t, lang, code, size, time } = useI18n();
  const { admin } = useMe();
  const list = useList<Workload>('/workloads', 60_000);
  const w = list.items?.find((x) => def(x).name === name && def(x).version === version);
  const change = useAct((status: string) => call('PUT', `/workloads/${name}/${version}/status`, { status }));
  return (
    <Loaded query={{ data: list.items && (w ?? null), error: list.error }}>
      {(x) => {
        if (!x) return <Empty>{t('error.not_found')}</Empty>;
        const d = def(x);
        return (
          <Page title={d.title[lang]} back={{ to: '/workloads', label: t('nav.workloads') }}
            actions={admin && (x.status === 'approved'
              ? <ConfirmButton label={t('workloads.disable')} text={t('workloads.disable_text')} onYes={() => change.mutate('disabled')} />
              : <ConfirmButton label={t('workloads.approve')} text={t('workloads.approve_text')} danger={false} onYes={() => change.mutate('approved')} />)}>
            <Failure error={change.error} />
            <div className="state-line"><Status value={x.status} /></div>
            <p>{d.description?.[lang]}</p>
            <div className="grid">
              <Card title={t('jobs.facts')}>
                <Facts items={[
                  [t('workloads.id'), `${d.name}@${d.version}`], [t('workloads.handler'), d.handler], [t('workloads.category'), code('category', d.category)], [t('models.can'), d.capability ? code('capability', d.capability) : t('workloads.no_model')],
                  [t('new.memory'), d.memoryMb && size(d.memoryMb)], [t('new.timeout'), d.timeoutSeconds && `${d.timeoutSeconds} s`], [t('new.attempts'), d.maxAttempts],
                  [t('workloads.locked'), d.locked?.join(', ')], [t('workloads.made'), `${time(x.createdAt)} · ${x.createdBy}`], [t('workloads.approved_by'), x.approvedBy && `${time(x.approvedAt)} · ${x.approvedBy}`],
                ]} />
              </Card>
              <Card title={t('workloads.example')}><Json value={d.example ?? d.defaults ?? {}} /></Card>
              <Card title={t('workloads.input')}><Json value={d.inputSchema} /></Card>
              <Card title={t('workloads.params')}><Json value={d.paramsSchema} /></Card>
              <Card title={t('workloads.output')}><Json value={d.outputSchema} /></Card>
              {admin && x.builtin && <Customize base={d} />}
            </div>
          </Page>
        );
      }}
    </Loaded>
  );
}

/** Makes a version of a workload with other defaults. It still runs the same handler. */
function Customize({ base }: { base: Definition }) {
  const { t } = useI18n();
  const go = useNavigate();
  const [name, setName] = useState(`custom.${base.name.split('.')[1]}`);
  const [en, setEn] = useState(base.title.en);
  const [fi, setFi] = useState(base.title.fi);
  const [defaults, setDefaults] = useState(JSON.stringify(base.defaults ?? {}, null, 2));
  const [locked, setLocked] = useState('');
  const [wrong, setWrong] = useState(false);
  const make = useAct((d: unknown) => call('POST', '/workloads', {
    name, version: '1.0.0', title: { en, fi }, handler: base.handler, defaults: d, locked: locked.split(',').map((x) => x.trim()).filter(Boolean),
  }), () => void go(`/workloads/${name}/1.0.0`));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    try {
      make.mutate(JSON.parse(defaults));
      setWrong(false);
    } catch {
      setWrong(true);
    }
  };
  return (
    <Card title={t('workloads.customize')}>
      <p className="quiet-text">{t('workloads.customize_note')}</p>
      <form onSubmit={submit}>
        <Field label={t('workloads.id')}>{(id) => <input id={id} required value={name} onChange={(e) => setName(e.target.value)} />}</Field>
        <Field label={t('workloads.title_en')}>{(id) => <input id={id} required value={en} onChange={(e) => setEn(e.target.value)} />}</Field>
        <Field label={t('workloads.title_fi')}>{(id) => <input id={id} required value={fi} onChange={(e) => setFi(e.target.value)} />}</Field>
        <Field label={t('workloads.defaults')}>{(id) => <textarea id={id} className="code" rows={6} value={defaults} onChange={(e) => setDefaults(e.target.value)} />}</Field>
        <Field label={t('workloads.locked')} hint={t('workloads.locked_hint')}>{(id) => <input id={id} value={locked} onChange={(e) => setLocked(e.target.value)} />}</Field>
        {wrong && <p className="message critical" role="alert">{t('new.not_json')}</p>}
        <Failure error={make.error} />
        <button type="submit" disabled={make.isPending}>{t('workloads.save_draft')}</button>
      </form>
    </Card>
  );
}
