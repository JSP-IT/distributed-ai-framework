// Uses the console in a real browser against a real controller and three real workers.
// npm run e2e   (needs Docker and Google Chrome)
import assert from 'node:assert/strict';
import { chrome, start } from './cluster.mjs';

const cluster = await start({ project: 'daf-e2e', port: 8524 });
const browser = await chrome();
const problems = [];
let steps = 0;
let page;
const step = async (name, fn) => {
  const began = Date.now();
  await fn();
  steps++;
  console.log(`ok ${steps} - ${name} (${((Date.now() - began) / 1000).toFixed(1)} s)`);
};
const watch = (p) => {
  p.on('console', (m) => { if (m.type() === 'error' && !/40[0-9]|422|429/.test(m.text())) problems.push(m.text()); });
  p.on('pageerror', (e) => problems.push(String(e)));
  return p;
};
const signIn = async (p, email, password) => {
  await p.goto(cluster.url);
  await p.getByLabel('Email address').fill(email);
  await p.getByLabel('Password').fill(password);
  await p.getByRole('button', { name: 'Sign in' }).click();
};
const go = async (name) => {
  await page.getByRole('navigation').getByRole('link', { name: new RegExp(`^${name}`) }).click(); // some have a count after the name
  await page.getByRole('heading', { level: 1, name }).waitFor();
};

try {
  page = watch(await (await browser.newContext({ locale: 'en-GB', viewport: { width: 1360, height: 900 } })).newPage());
  await step('a wrong password is refused and the right one lets in', async () => {
    await signIn(page, cluster.email, 'not the password');
    await page.getByRole('alert').getByText('The email address or the password is wrong.').waitFor();
    await page.getByLabel('Password').fill(cluster.password);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await page.getByRole('heading', { level: 1, name: 'Overview' }).waitFor();
  });

  await step('a computer joins: token, fingerprint, approval', async () => {
    await page.getByRole('link', { name: /^Enrollment/ }).click();
    await page.getByLabel('For which computer').fill('First computer');
    await page.getByRole('button', { name: 'Make a token' }).click();
    const token = await page.locator('code.secret').textContent();
    assert.match(token, /^dafe1\./);
    cluster.work(1, token);
    const shown = page.locator('code.fingerprint');
    await shown.waitFor({ timeout: 20_000 }); // the page notices it without a reload
    assert.equal((await shown.textContent()).replaceAll(' ', ''), await cluster.fingerprint(1));
    await page.getByRole('button', { name: 'Approve' }).click();
    await page.getByText('Nobody is waiting.').waitFor();
  });
  await Promise.all([2, 3].map((n) => cluster.enroll(n)));
  await cluster.connected(3);

  await step('the overview shows every connected node', async () => {
    await go('Overview');
    for (const n of cluster.names) await page.getByRole('link', { name: `${n}: Ready` }).waitFor({ timeout: 15_000 });
    await page.getByText('3 / 3').waitFor();
  });

  await step('a batch from the form is shared, and its results are readable', async () => {
    await go('Jobs');
    await page.getByRole('link', { name: 'New job' }).click();
    await page.getByLabel('Name', { exact: true }).fill('Browser batch');
    await page.getByLabel('Texts').fill(Array.from({ length: 18 }, (_, i) => `Text number ${i + 1}. It has two sentences.`).join('\n'));
    await page.getByRole('button', { name: 'On every line' }).click();
    await page.getByText('18 items').waitFor();
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.getByText('Choose files', { exact: true }).click()]);
    await chooser.setFiles({ name: 'notes.txt', mimeType: 'text/plain', buffer: Buffer.from('A text from a file. It is the last one.') });
    await page.getByText('notes.txt').waitFor();
    await page.getByText('19 items').waitFor();
    await page.getByLabel('Settings').fill('{"maxSentences": 1}');
    await page.getByRole('button', { name: 'Submit the job' }).click();
    await page.getByRole('heading', { level: 1, name: 'Browser batch' }).waitFor();
    await page.locator('.state-line').getByText('Succeeded').waitFor({ timeout: 40_000 });
    await page.getByText('Made by the mock model').waitFor();
    for (const n of cluster.names) await page.locator('.hbars').getByText(n).waitFor();
    await page.getByText('Text number 7.', { exact: true }).click();
    await page.getByText('"summary": "Text number 7."').waitFor();
    await page.getByText('A text from a file.', { exact: true }).waitFor();
  });

  await step('a pipeline combines the work of its stages', async () => {
    await go('Jobs');
    await page.getByRole('link', { name: 'New job' }).click();
    await page.getByRole('button', { name: 'Stages (JSON)' }).click();
    await page.getByRole('button', { name: 'Submit the job' }).click();
    await page.locator('.state-line').getByText('Succeeded').waitFor({ timeout: 40_000 });
    await page.getByText('"valid": 2').waitFor();
    await page.getByRole('button', { name: 'Tasks', exact: true }).click();
    await page.getByRole('button', { name: 'invoice.md' }).first().click();
    await page.locator('.detail').getByText('Input').waitFor();
  });

  await step('a job that nobody can take tells why, and can be cancelled', async () => {
    const { id } = await cluster.api('POST', '/jobs', { name: 'Impossible', workload: 'text.summarize', items: [{ input: { text: 'a' } }], requirements: { labels: { site: 'moon' } } });
    await go('Queue');
    await page.getByRole('row', { name: /Impossible/ }).getByText('Other labels (3)').waitFor();
    await page.getByRole('link', { name: 'Impossible' }).click();
    await page.getByRole('button', { name: 'Cancel the job' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Cancel the job' }).click();
    await page.locator('.state-line').getByText('Cancelled').waitFor();
    assert.equal((await cluster.api('GET', `/jobs/${id}`)).status, 'cancelled');
  });

  await step('a node is paused, limited and resumed', async () => {
    await go('Nodes');
    await page.getByRole('link', { name: 'worker-2' }).click();
    await page.getByRole('button', { name: 'Pause' }).click();
    await page.locator('.state-line').getByText('Paused from the console').waitFor();
    await page.getByRole('button', { name: 'Resume' }).click();
    await page.locator('.state-line').getByText('Ready').waitFor();
    await page.getByLabel('Tasks at the same time').fill('1');
    await page.getByRole('button', { name: 'Save' }).click();
    await page.getByText('Saved.').waitFor();
    await cluster.until('the limit', async () => (await cluster.api('GET', '/nodes')).items.find((n) => n.name === 'worker-2').limits.maxConcurrentTasks === 1);
  });

  await step('the charts have a table and follow the keyboard', async () => {
    await go('Performance');
    const chart = page.getByRole('img', { name: 'Tasks that ended' });
    await chart.focus();
    await page.keyboard.press('ArrowLeft');
    await page.locator('.tip').waitFor();
    await page.getByRole('button', { name: 'Table' }).first().click();
    await page.getByRole('region', { name: 'Tasks that ended' }).waitFor();
  });

  await step('a lost worker is noticed', async () => {
    cluster.compose(['kill', 'worker-3']);
    await go('Notifications');
    await page.getByText(/The connection to worker-3 was lost/).waitFor({ timeout: 20_000 });
    await page.getByRole('button', { name: 'Acknowledge all' }).click();
    await page.getByText('No new notifications.').waitFor();
    cluster.compose(['start', 'worker-3']);
  });

  await step('a viewer sees no administration', async () => {
    await go('Users and tokens');
    await page.getByText('Add a user').first().click();
    await page.getByLabel('Email address').fill('viewer@example.com');
    await page.getByLabel('Name', { exact: true }).first().fill('Viewer');
    await page.getByLabel('Password').fill('a long password');
    await page.getByRole('button', { name: 'Add a user' }).click();
    await page.getByRole('cell', { name: 'viewer@example.com' }).waitFor();
    const other = watch(await (await browser.newContext({ locale: 'en-GB' })).newPage());
    await signIn(other, 'viewer@example.com', 'a long password');
    await other.getByRole('heading', { level: 1, name: 'Overview' }).waitFor();
    assert.equal(await other.getByRole('link', { name: 'Audit log' }).count(), 0);
    await other.goto(`${cluster.url}/enrollment`);
    await other.getByRole('heading', { level: 1, name: 'Overview' }).waitFor();
    await other.context().close();
  });

  await step('an auditor reads the administration, and nothing can be changed', async () => {
    await cluster.api('POST', '/users', { email: 'auditor@example.com', displayName: 'Auditor', role: 'auditor', password: 'a long password' });
    const other = watch(await (await browser.newContext({ locale: 'en-GB' })).newPage());
    await signIn(other, 'auditor@example.com', 'a long password');
    await other.getByRole('link', { name: 'Users and tokens' }).click();
    await other.getByRole('cell', { name: 'viewer@example.com' }).waitFor();
    assert.equal(await other.getByRole('main').locator('button, select, input, summary').count(), 0);
    await other.getByRole('link', { name: 'Audit log' }).click();
    await other.getByRole('cell', { name: 'enrollment.approve' }).first().waitFor();
    await other.goto(`${cluster.url}/enrollment`);
    await other.getByRole('heading', { level: 1, name: 'Overview' }).waitFor();
    await other.context().close();
  });

  await step('the console follows the choice of a common start page, and tells its own', async () => {
    const context = await browser.newContext({ locale: 'en-GB', colorScheme: 'light' });
    const other = watch(await context.newPage());
    const home = `http://daf.workbench.localhost:${new URL(cluster.url).port}`;
    const choose = (language, theme) => context.addCookies([{ name: 'workbench_preferences', value: `language=${language}&theme=${theme}&domain=workbench.localhost`, domain: '.workbench.localhost', path: '/' }]);
    const chosen = async () => (await context.cookies()).filter((c) => c.name === 'workbench_preferences').map((c) => [c.value, c.domain, c.sameSite]);
    await choose('fi', 'dark');
    await other.goto(home);
    await other.getByLabel('Sähköpostiosoite').fill('auditor@example.com');
    assert.equal(await other.evaluate(() => getComputedStyle(document.body).backgroundColor), 'rgb(16, 23, 24)');
    await choose('en', 'light');
    await other.evaluate(() => window.dispatchEvent(new Event('focus')));
    assert.equal(await other.getByLabel('Email address').inputValue(), 'auditor@example.com');
    await other.getByLabel('Password').fill('a long password');
    await other.getByRole('button', { name: 'Sign in' }).click();
    await other.getByRole('link', { name: 'Auditor', exact: true }).click();
    await other.getByRole('button', { name: 'Suomi' }).click();
    await other.getByRole('button', { name: 'Tumma' }).click();
    assert.deepEqual(await chosen(), [['language=fi&theme=dark&domain=workbench.localhost', '.workbench.localhost', 'Lax']]);
    await cluster.until('the language of the account', async () => (await cluster.api('GET', '/users')).items.find((u) => u.email === 'auditor@example.com').language === 'fi');
    await context.close();
  });

  await step('every page works in Finnish, in the dark and on a phone', async () => {
    await page.goto(`${cluster.url}/profile`);
    await page.getByRole('button', { name: 'Suomi' }).click();
    await page.getByRole('button', { name: 'Tumma' }).click();
    const nodes = (await cluster.api('GET', '/nodes')).items;
    const jobs = (await cluster.api('GET', '/jobs')).items;
    const paths = ['/', '/nodes', `/nodes/${nodes[0].id}`, '/enrollment', '/models', '/jobs', '/jobs/new', `/jobs/${jobs[1].id}`, '/queue', '/history', '/performance', '/workloads', '/workloads/text.summarize/1.0.0', '/notifications', '/access', '/audit', '/profile'];
    for (const width of [1360, 390]) {
      await page.setViewportSize({ width, height: 844 });
      for (const path of paths) {
        await page.goto(cluster.url + path);
        await page.getByRole('heading', { level: 1 }).waitFor();
        await page.getByText('Ladataan…').first().waitFor({ state: 'detached' });
        const report = await page.evaluate(() => ({
          over: document.documentElement.scrollWidth - document.documentElement.clientWidth,
          unnamed: [...document.querySelectorAll('input, select, textarea, button, a')].filter((e) => !(e.labels?.length || e.getAttribute('aria-label') || e.textContent.trim())).map((e) => e.outerHTML.slice(0, 80)),
          dark: getComputedStyle(document.body).backgroundColor,
          lang: document.documentElement.lang,
        }));
        assert.ok(report.over <= 0, `${path} is ${report.over} px too wide at ${width}`);
        assert.deepEqual(report.unnamed, [], path);
        assert.equal(report.dark, 'rgb(16, 23, 24)');
        assert.equal(report.lang, 'fi');
      }
    }
  });
  assert.deepEqual(problems, [], 'errors in the browser');
  console.log(`${steps} browser tests passed`);
} catch (e) {
  console.error(e);
  console.error('errors in the browser:', problems);
  if (process.env.DAF_E2E_PICTURE) await page?.screenshot({ path: process.env.DAF_E2E_PICTURE, fullPage: true });
  process.exitCode = 1;
} finally {
  await browser.close();
  cluster.down();
}
