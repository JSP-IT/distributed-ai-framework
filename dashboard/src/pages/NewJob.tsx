import { useState, type ChangeEvent, type FormEvent } from 'react';
import { useNavigate } from 'react-router';
import { call, useAct, useList, type Definition, type ModelInfo, type Workload } from '../api.ts';
import { useI18n } from '../i18n/index.tsx';
import { Card, Check, Choice, Failure, Field, Loaded, Page } from '../ui.tsx';
import { classes } from './Nodes.tsx';
import { def } from './Workloads.tsx';

/** One item for each block of text; blocks are separated by empty lines, or each line is a block. */
export function textItems(text: string, by: 'lines' | 'blocks'): string[] {
  return text.split(by === 'lines' ? /\r?\n/ : /\r?\n\s*\r?\n/).map((x) => x.trim()).filter(Boolean);
}

/** The field of the input that takes a text, when the workload has a simple input. */
export function textField(d: Definition): string | null {
  const p = d.inputSchema.properties as Record<string, { type?: string }> | undefined;
  return ['text', 'content'].find((k) => p?.[k]?.type === 'string') ?? null;
}

const types: Record<string, string> = { md: 'text/markdown', markdown: 'text/markdown', html: 'text/html', htm: 'text/html', csv: 'text/csv', json: 'application/json' };

export const pipelineExample = {
  name: 'Documents', mode: 'pipeline', classification: 'internal',
  items: [{ id: 'invoice.md', input: { content: '# Invoice 1042\n\nThe invoice total is 420 euros.', contentType: 'text/markdown' } }, { id: 'agreement.txt', input: { content: 'This agreement is between two parties.' } }],
  stages: [
    { name: 'extract', workload: 'document.process' },
    { name: 'classify', workload: 'document.classify', dependsOn: ['extract'], input: { text: '$stages.extract.text' }, params: { labels: [{ name: 'invoice', description: 'invoice total due' }, { name: 'agreement', description: 'agreement between parties' }] } },
    { name: 'summarize', workload: 'text.summarize', dependsOn: ['extract'], input: { text: '$stages.extract.text' }, params: { maxSentences: 1 } },
    {
      name: 'combine', workload: 'results.combine', scope: 'job', dependsOn: ['classify', 'summarize'], allowFailedDependencies: true,
      input: { items: { $each: { id: '$itemId', label: '$stages.classify.label', summary: '$stages.summarize.summary' } } }, params: { requiredFields: ['label', 'summary'], groupBy: 'label' },
    },
  ],
};

export function NewJobPage() {
  const { t } = useI18n();
  const [form, setForm] = useState<'form' | 'json'>('form');
  const workloads = useList<Workload>('/workloads', 60_000);
  return (
    <Page title={t('jobs.new')} back={{ to: '/jobs', label: t('nav.jobs') }}>
      <div className="filters"><Choice label={t('new.how')} value={form} onChange={setForm} options={[['form', t('new.batch')], ['json', t('new.pipeline')]]} /></div>
      {form === 'json' ? <JsonForm /> : (
        <Loaded query={{ data: workloads.items, error: workloads.error }}>
          {(list) => <BatchForm definitions={list.filter((w) => w.status === 'approved').map(def).filter((d) => d.name !== 'results.combine')} />}
        </Loaded>
      )}
    </Page>
  );
}

function useSubmit() {
  const go = useNavigate();
  return useAct((job: unknown) => call<{ id: string }>('POST', '/jobs', job), (r) => void go(`/jobs/${r.id}`));
}

function JsonForm() {
  const { t } = useI18n();
  const [text, setText] = useState(JSON.stringify(pipelineExample, null, 2));
  const [wrong, setWrong] = useState(false);
  const submit = useSubmit();
  return (
    <Card>
      <p className="quiet-text">{t('new.pipeline_note')}</p>
      <form onSubmit={(e) => {
        e.preventDefault();
        let job: unknown;
        try { job = JSON.parse(text); } catch { return setWrong(true); }
        setWrong(false);
        submit.mutate(job);
      }}>
        <Field label={t('new.json')}>{(id) => <textarea id={id} className="code" rows={26} spellCheck={false} value={text} onChange={(e) => setText(e.target.value)} />}</Field>
        {wrong && <p className="message critical" role="alert">{t('new.not_json')}</p>}
        <Failure error={submit.error} />
        <button type="submit" className="primary" disabled={submit.isPending}>{t('new.submit')}</button>
      </form>
    </Card>
  );
}

function BatchForm({ definitions }: { definitions: Definition[] }) {
  const { t, lang, code, size } = useI18n();
  const models = useList<ModelInfo>('/models').items ?? [];
  const [chosen, setChosen] = useState('text.summarize');
  const d = definitions.find((x) => x.name === chosen) ?? definitions[0]!;
  const field = textField(d);
  const [name, setName] = useState('');
  const [text, setText] = useState('');
  const [by, setBy] = useState<'lines' | 'blocks'>('blocks');
  const [files, setFiles] = useState<{ name: string; content: string }[]>([]);
  const [itemsJson, setItemsJson] = useState<string | null>(null);
  const [params, setParams] = useState<string | null>(null);
  const [priority, setPriority] = useState(5);
  const [classification, setClassification] = useState('internal');
  const [external, setExternal] = useState(false);
  const [discard, setDiscard] = useState(false);
  const [model, setModel] = useState('');
  const [gpu, setGpu] = useState(false);
  const [labels, setLabels] = useState('');
  const [wrong, setWrong] = useState(false);
  const submit = useSubmit();
  const example = (d.example as { input?: unknown; params?: unknown } | undefined) ?? {};
  const paramText = params ?? JSON.stringify(example.params ?? d.defaults ?? {}, null, 2);
  const inputText = itemsJson ?? JSON.stringify([{ id: '1', input: example.input ?? {} }], null, 2);
  const count = field ? textItems(text, by).length + files.length : null;

  const read = async (e: ChangeEvent<HTMLInputElement>) => {
    const list = [...(e.target.files ?? [])];
    setFiles(await Promise.all(list.map(async (f) => ({ name: f.name, content: await f.text() }))));
  };
  const send = (e: FormEvent) => {
    e.preventDefault();
    let items: unknown;
    let p: unknown;
    try {
      p = JSON.parse(paramText);
      items = field
        ? [
            ...textItems(text, by).map((x, i) => ({ id: String(i + 1), input: { [field]: x } })),
            ...files.map((f) => ({ id: f.name, input: field === 'content' ? { content: f.content, name: f.name, contentType: types[f.name.split('.').pop()!.toLowerCase()] ?? 'text/plain' } : { [field]: f.content } })),
          ]
        : JSON.parse(inputText);
    } catch {
      return setWrong(true);
    }
    setWrong(false);
    submit.mutate({
      name: name || d.title[lang], workload: d.name, version: d.version, params: p, items, priority, classification, allowExternalProviders: external, discardInputs: discard,
      requirements: {
        ...(model ? { model } : {}), ...(gpu ? { needsGpu: true } : {}),
        ...(labels.trim() ? { labels: Object.fromEntries(labels.split(',').map((x) => { const [k, ...v] = x.split('='); return [k!.trim(), v.join('=').trim()]; })) } : {}),
      },
    });
  };
  return (
    <form onSubmit={send} className="grid">
      <Card title={t('new.what')}>
        <Field label={t('workloads.workload')} hint={d.description?.[lang]}>
          {(id) => <select id={id} value={d.name} onChange={(e) => { setChosen(e.target.value); setParams(null); setItemsJson(null); setModel(''); }}>{definitions.filter((x, i) => definitions.findIndex((y) => y.name === x.name) === i).map((x) => <option key={x.name} value={x.name}>{x.title[lang]}</option>)}</select>}
        </Field>
        <Field label={t('common.name')}>{(id) => <input id={id} maxLength={200} placeholder={d.title[lang]} value={name} onChange={(e) => setName(e.target.value)} />}</Field>
        <Field label={t('workloads.params')} hint={t('new.params_hint')}>{(id) => <textarea id={id} className="code" rows={7} spellCheck={false} value={paramText} onChange={(e) => setParams(e.target.value)} />}</Field>
      </Card>
      <Card title={t('new.items')}>
        {field ? (
          <>
            <Field label={t('new.text')} hint={t('new.count', { n: count! })}>{(id) => <textarea id={id} rows={9} value={text} onChange={(e) => setText(e.target.value)} />}</Field>
            <Choice label={t('new.split')} value={by} onChange={setBy} options={[['blocks', t('new.blocks')], ['lines', t('new.lines')]]} />
            <Field label={t('new.files')} hint={t('new.files_hint')}>{(id) => (
              // The browser writes its own button in its own language, so the console draws one.
              <div className="file">
                <input id={id} type="file" multiple accept=".txt,.md,.markdown,.html,.htm,.csv,.json" onChange={(e) => void read(e)} />
                <label htmlFor={id} className="button">{t('new.choose_files')}</label>
                <span>{files.length ? files.map((f) => f.name).join(', ') : t('new.no_files')}</span>
              </div>
            )}</Field>
          </>
        ) : <Field label={t('new.items_json')}>{(id) => <textarea id={id} className="code" rows={14} spellCheck={false} value={inputText} onChange={(e) => setItemsJson(e.target.value)} />}</Field>}
      </Card>
      <Card title={t('new.where')}>
        {d.capability && (
          <Field label={t('models.model')}>
            {(id) => <select id={id} value={model} onChange={(e) => setModel(e.target.value)}><option value="">{t('new.any_model')}</option>{models.filter((x) => x.capabilities.includes(d.capability!)).map((x) => <option key={x.name} value={x.name}>{x.name}</option>)}</select>}
          </Field>
        )}
        <Field label={t('nodes.labels')} hint={t('policy.labels_hint')}>{(id) => <input id={id} value={labels} onChange={(e) => setLabels(e.target.value)} />}</Field>
        <Check label={t('new.gpu')} checked={gpu} onChange={setGpu} />
        {d.memoryMb ? <p className="hint">{t('new.memory')}: {size(d.memoryMb)}</p> : null}
      </Card>
      <Card title={t('new.rules')}>
        <Field label={t('jobs.priority')} hint={t('new.priority_hint')}>{(id) => <input id={id} type="number" min={0} max={9} required value={priority} onChange={(e) => setPriority(Number(e.target.value))} />}</Field>
        <Field label={t('jobs.classification')} hint={t('new.class_hint')}>{(id) => <select id={id} value={classification} onChange={(e) => setClassification(e.target.value)}>{classes.map((c) => <option key={c} value={c}>{code('class', c)}</option>)}</select>}</Field>
        <Check label={t('jobs.external')} hint={t('new.external_hint')} checked={external} onChange={setExternal} />
        <Check label={t('jobs.discard')} hint={t('new.discard_hint')} checked={discard} onChange={setDiscard} />
      </Card>
      <div className="wide">
        {wrong && <p className="message critical" role="alert">{t('new.not_json')}</p>}
        <Failure error={submit.error} />
        <button type="submit" className="primary" disabled={submit.isPending || count === 0}>{t('new.submit')}</button>
      </div>
    </form>
  );
}
