// Takes the pictures of the documentation: English in docs/screenshots, Finnish with the same names in
// docs/screenshots/fi. Each language gets a cluster of its own with example data in that language.
//   npm run screenshots          both languages
//   npm run screenshots -- fi    one of them
// The work is done by real workers with the mock model. The times of the finished jobs are moved to the past day, and
// the earlier measurements of the computers are invented, so that the charts have something to show.
import { mkdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { chrome, start } from './cluster.mjs';

const TEXTS = {
  en: {
    locale: 'en-GB', admin: 'Alex Example', nodes: ['Office workstation', 'Library computer', 'Small server'], waiting: 'Library computer',
    jobs: ['Customer feedback, week 50', 'Meeting notes of the autumn', 'Product texts', 'Support requests', 'Course feedback', 'Minutes of the board'],
    current: 'Reports of the year', pipeline: 'Sort incoming documents',
    text: (i) => `Report ${i} tells about the work of the year. The budget held. Two new people started in the spring.`,
    documents: [
      ['invoice-1042.md', 'text/markdown', '# Invoice 1042\n\nThe invoice total is 420 euros. Payment is due in thirty days.'],
      ['agreement.html', 'text/html', '<h1>Agreement</h1><p>This agreement is between two parties. It is valid until the end of the year.</p>'],
      ['meeting.txt', 'text/plain', 'Meeting notes. The meeting was on Monday. Twelve people were present.'],
      ['invoice-1043.md', 'text/markdown', '# Invoice 1043\n\nThe invoice total is 99 euros. Payment is due today.'],
    ],
    labels: [['invoice', 'invoice total payment due'], ['agreement', 'agreement between parties valid'], ['notes', 'meeting notes people present']],
  },
  fi: {
    locale: 'fi-FI', admin: 'Aino Esimerkki', nodes: ['Toimiston työasema', 'Kirjaston kone', 'Pieni palvelin'], waiting: 'Kirjaston kone',
    jobs: ['Asiakaspalaute, viikko 50', 'Syksyn kokousmuistiot', 'Tuotetekstit', 'Tukipyynnöt', 'Kurssipalaute', 'Hallituksen pöytäkirjat'],
    current: 'Vuoden raportit', pipeline: 'Lajittele saapuneet asiakirjat',
    text: (i) => `Raportti ${i} kertoo vuoden työstä. Budjetti piti. Keväällä aloitti kaksi uutta ihmistä.`,
    documents: [
      ['lasku-1042.md', 'text/markdown', '# Lasku 1042\n\nLaskun loppusumma on 420 euroa. Maksuaikaa on kolmekymmentä päivää.'],
      ['sopimus.html', 'text/html', '<h1>Sopimus</h1><p>Tämä sopimus on tehty kahden osapuolen välille. Se on voimassa vuoden loppuun.</p>'],
      ['kokous.txt', 'text/plain', 'Muistio. Kokous pidettiin maanantaina. Läsnä oli kaksitoista ihmistä.'],
      ['lasku-1043.md', 'text/markdown', '# Lasku 1043\n\nLaskun loppusumma on 99 euroa. Maksu erääntyy tänään.'],
    ],
    labels: [['lasku', 'lasku laskun loppusumma maksu'], ['sopimus', 'sopimus osapuolen voimassa'], ['muistio', 'muistio kokous läsnä']],
  },
};

const pipeline = (x) => ({
  name: x.pipeline, mode: 'pipeline',
  items: x.documents.map(([id, contentType, content]) => ({ id, input: { name: id, contentType, content } })),
  stages: [
    { name: 'extract', workload: 'document.process' },
    { name: 'classify', workload: 'document.classify', dependsOn: ['extract'], input: { text: '$stages.extract.text' }, params: { labels: x.labels.map(([name, description]) => ({ name, description })) } },
    { name: 'summarize', workload: 'text.summarize', dependsOn: ['extract'], input: { text: '$stages.extract.text' }, params: { maxSentences: 1 } },
    { name: 'combine', workload: 'results.combine', scope: 'job', dependsOn: ['classify', 'summarize'],
      input: { items: { $each: { id: '$itemId', label: '$stages.classify.label', summary: '$stages.summarize.summary' } } }, params: { requiredFields: ['label', 'summary'], groupBy: 'label' } },
  ],
});
const batch = (x, name, n, more) => ({ name, workload: 'text.summarize', params: { maxSentences: 1 }, items: Array.from({ length: n }, (_, i) => ({ input: { text: x.text(i + 1) } })), ...more });

async function take(lang) {
  const x = TEXTS[lang];
  const dir = fileURLToPath(new URL(`../../docs/screenshots${lang === 'fi' ? '/fi' : ''}/`, import.meta.url));
  mkdirSync(dir, { recursive: true });
  const cluster = await start({ project: `daf-shots-${lang}`, port: lang === 'fi' ? 8526 : 8525, names: x.nodes });
  const browser = await chrome();
  try {
    await cluster.api('PATCH', '/me', { displayName: x.admin, language: lang });
    const context = async (options) => {
      const c = await browser.newContext({ locale: x.locale, timezoneId: 'Europe/Helsinki', colorScheme: 'light', viewport: { width: 1280, height: 860 }, storageState: state, ...options });
      return c;
    };
    let state;
    const first = await context();
    const signedIn = await first.request.post(`${cluster.url}/api/v1/auth/login`, { headers: { 'X-Requested-With': 'screenshots' }, data: { email: cluster.email, password: cluster.password } });
    if (!signedIn.ok()) throw new Error(`sign-in: ${signedIn.status()}`);
    state = await first.storageState();
    await first.close();
    const picture = async (name, path, options, prepare) => {
      const c = await context(options);
      const page = await c.newPage();
      await page.goto(cluster.url + path);
      await page.getByRole('heading', { level: 1 }).waitFor();
      await page.waitForTimeout(700); // the events keep a connection open, so the network never becomes idle
      await prepare?.(page);
      if ((await page.locator('html').getAttribute('lang')) !== lang) throw new Error(`${name} is not in ${lang}`);
      await page.screenshot({ path: `${dir}${name}.png` });
      await c.close();
      console.log(`${lang} ${name}`);
    };

    // The pictures do not tell whose computer they were made on.
    const hide = () => cluster.sql(['nodes', 'enrollments'].map((table) => `update ${table} set capabilities = capabilities || jsonb_build_object('deviceModel', 'Example PC',
      'cpu', (capabilities->'cpu') || '{"model": "Example processor"}', 'os', (capabilities->'os') || '{"kernel": "6.12"}');`).join('\n'));

    await cluster.enroll(1);
    await cluster.enroll(3);
    // The second computer asks to join and waits for the approval.
    cluster.work(2, (await cluster.api('POST', '/enrollment/tokens', { label: x.waiting })).token);
    const request = await cluster.until('the request', async () => (await cluster.api('GET', '/enrollment/requests')).items.find((r) => r.status === 'pending'));
    hide();
    await picture('enrollment', '/enrollment');
    await cluster.api('POST', `/enrollment/requests/${request.id}/approve`);
    await cluster.connected(3);

    const earlier = [];
    for (const [i, name] of x.jobs.entries()) earlier.push((await cluster.api('POST', '/jobs', batch(x, name, 8 + ((i * 7) % 12)))).id);
    for (const id of earlier) await cluster.finished(id);
    // One of them lost a computer on the way.
    const lost = (await cluster.api('POST', '/jobs', batch(x, x.jobs[3], 14))).id;
    const names = Object.fromEntries((await cluster.api('GET', '/nodes')).items.map((n) => [n.name, n.id]));
    await cluster.until('tasks on the computer', async () => (await cluster.api('GET', `/nodes/${names[x.nodes[1]]}`)).runningTasks > 0);
    cluster.compose(['kill', 'worker-2']);
    await cluster.finished(lost);
    earlier.push(lost);
    cluster.compose(['start', 'worker-2']);
    await cluster.connected(3);
    const sorted = (await cluster.api('POST', '/jobs', pipeline(x))).id;
    await cluster.finished(sorted);

    // The finished jobs move to the past day.
    cluster.sql(earlier.map((id, i) => {
      const back = `interval '${(earlier.length - i) * 170 - 40} minutes'`;
      return `update jobs set created_at = created_at - ${back}, started_at = started_at - ${back}, finished_at = finished_at - ${back} where id = '${id}';
        update tasks set queued_at = queued_at - ${back}, finished_at = finished_at - ${back} where job_id = '${id}';
        update attempts set leased_at = leased_at - ${back}, started_at = started_at - ${back}, finished_at = finished_at - ${back} where job_id = '${id}';
        update notifications set created_at = created_at - ${back} where job_id = '${id}';`;
    }).join('\n'));
    // Invented measurements for the past day: quiet nights, busier days, each computer a little different.
    cluster.sql(`insert into node_metrics (node_id, at, cpu_percent, memory_used_mb, memory_total_mb, gpu_percent, latency_ms, temperature_c, running_tasks, network_mb)
      select n.id, t, 12 + 9 * k + 26 * day + 6 * abs(sin(extract(epoch from t) / 5000 + k)), (0.045 + 0.008 * k + 0.05 * day) * total, total, 0, 0.4 + 0.3 * abs(sin(extract(epoch from t) / 3000 + k)), 44 + 3 * k + 14 * day,
        round(2 * day * abs(sin(extract(epoch from t) / 4000 + k))), 0.4 * day
      from (select id, row_number() over (order by name) - 1 as k, (capabilities->>'memoryTotalMb')::int as total from nodes) n,
        lateral (select t, greatest(0, sin((extract(epoch from t at time zone 'Europe/Helsinki') / 86400 - 0.29) * 2 * pi())) as day
          from generate_series(now() - interval '23 hours 50 minutes', now() - interval '10 minutes', interval '5 minutes') t) s
      on conflict do nothing;`);

    hide();
    const now = (await cluster.api('POST', '/jobs', batch(x, x.current, 48, { priority: 7 }))).id;
    await cluster.api('POST', '/jobs', batch(x, x.jobs[0], 12, { priority: 3 }));
    await cluster.until('progress', async () => ((await cluster.api('GET', `/jobs/${now}`)).counts.main?.succeeded ?? 0) >= 9);
    await picture('overview', '/', { viewport: { width: 1280, height: 1180 } });
    await picture('job', `/jobs/${now}`);
    await picture('queue', '/queue');
    await picture('overview-dark', '/', { colorScheme: 'dark', viewport: { width: 1280, height: 1180 } });
    await picture('phone-overview', '/', { viewport: { width: 390, height: 844 }, deviceScaleFactor: 2 });
    await picture('jobs', '/jobs');
    await picture('nodes', '/nodes');
    await cluster.finished(now);
    await picture('node', `/nodes/${names[x.nodes[0]]}`, { viewport: { width: 1280, height: 1500 } });
    await picture('pipeline', `/jobs/${sorted}`, { viewport: { width: 1280, height: 1000 } });
    await picture('new-job', '/jobs/new', { viewport: { width: 1280, height: 1100 } });
    await picture('performance', '/performance', { viewport: { width: 1280, height: 1180 } });
    await picture('history', '/history');
    await picture('models', '/models');
    await picture('workloads', '/workloads');
    await picture('notifications', '/notifications');
  } finally {
    await browser.close();
    cluster.down();
  }
}

const asked = process.argv.slice(2);
const languages = asked.length ? asked : Object.keys(TEXTS);
if (languages.some((l) => !TEXTS[l])) throw new Error('Usage: npm run screenshots [-- en|fi]');
for (const l of languages) await take(l);
