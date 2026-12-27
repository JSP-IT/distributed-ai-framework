// Starts a controller, a database and three workers of deployment/demo in containers of their own, for the browser test
// and the screenshots. Set DAF_SKIP_BUILD=1 to use the images of an earlier build.
import { execFileSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const file = fileURLToPath(new URL('../../deployment/demo/compose.yaml', import.meta.url));

export async function start({ project, port, names = ['worker-1', 'worker-2', 'worker-3'] }) {
  const dir = mkdtempSync(join(tmpdir(), 'daf-e2e-'));
  const envFile = join(dir, 'env');
  const password = randomBytes(12).toString('hex');
  const env = {
    DEMO_PROJECT: project, DEMO_PORT: port, DEMO_DB_PASSWORD: randomBytes(16).toString('hex'), DEMO_SECRET_KEY: randomBytes(32).toString('base64'), DEMO_ADMIN_PASSWORD: password,
    ...Object.fromEntries(names.map((n, i) => [`DEMO_NAME_${i + 1}`, `'${n}'`])),
  };
  const save = () => {
    writeFileSync(envFile, Object.entries(env).map(([k, v]) => `${k}=${v}\n`).join(''));
    chmodSync(envFile, 0o600);
  };
  save();
  const compose = (args, input) =>
    execFileSync('docker', ['compose', '-f', file, '--env-file', envFile, ...args], { encoding: 'utf8', input, stdio: [input === undefined ? 'ignore' : 'pipe', 'pipe', 'pipe'], maxBuffer: 1 << 26 });
  const down = () => {
    compose(['down', '--volumes', '--remove-orphans']);
    rmSync(dir, { recursive: true, force: true });
  };
  const url = `http://localhost:${port}`;
  const email = 'admin@example.com';
  try {
    if (!process.env.DAF_SKIP_BUILD) compose(['build', 'controller', 'worker-1']);
    compose(['up', '-d', '--wait', 'controller']);
  } catch (e) {
    console.error(e.stderr ?? e);
    down();
    throw e;
  }
  let cookie = '';
  const api = async (method, path, body) => {
    const res = await fetch(`${url}/api/v1${path}`, {
      method, headers: { 'X-Requested-With': 'e2e', Cookie: cookie, ...(body ? { 'Content-Type': 'application/json' } : {}) }, body: body && JSON.stringify(body),
    });
    if (!res.ok) throw new Error(`${method} ${path}: ${res.status} ${await res.text()}`);
    if (res.headers.has('set-cookie')) cookie = res.headers.get('set-cookie').split(';')[0];
    return res.status === 204 ? null : res.json();
  };
  await api('POST', '/auth/login', { email, password });
  const until = async (what, fn, seconds = 40) => {
    for (const end = Date.now() + seconds * 1000; Date.now() < end; await new Promise((r) => setTimeout(r, 250))) {
      const v = await fn();
      if (v) return v;
    }
    throw new Error(`waited in vain for ${what}`);
  };
  return {
    url, email, password, names, api, compose, down, until,
    /** Starts worker n (1 to 3) with a token. */
    work: (n, token) => {
      env[`DEMO_TOKEN_${n}`] = token;
      save();
      compose(['up', '-d', '--no-deps', `worker-${n}`]);
    },
    /** The fingerprint that the agent itself shows. */
    fingerprint: (n) => until(`the fingerprint of worker ${n}`, () => /keyFingerprint\W+([0-9a-f]{64})/.exec(compose(['logs', '--no-log-prefix', `worker-${n}`]))?.[1]),
    sql: (text) => compose(['exec', '-T', 'db', 'psql', '-v', 'ON_ERROR_STOP=1', '-U', 'daf', '-d', 'daf', '-q'], text),
    async enroll(n) {
      this.work(n, (await api('POST', '/enrollment/tokens', { label: names[n - 1] })).token);
      const request = await until('the request', async () => (await api('GET', '/enrollment/requests')).items.find((r) => r.nodeName === names[n - 1] && r.status === 'pending'));
      if (request.keyFingerprint !== (await this.fingerprint(n))) throw new Error('another fingerprint');
      await api('POST', `/enrollment/requests/${request.id}/approve`);
    },
    connected: (count) => until(`${count} nodes`, async () => (await api('GET', '/overview')).nodes.accepting >= count),
    finished: (id) => until('the end of the job', async () => { const j = await api('GET', `/jobs/${id}`); return !['queued', 'running'].includes(j.status) && j; }, 90),
  };
}

export async function chrome() {
  const { chromium } = await import('playwright-core');
  // Google Chrome of the machine; no browser is downloaded.
  return chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' });
}
