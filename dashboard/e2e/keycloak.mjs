// Signs in to the console through a real Keycloak in a real browser, and out in both directions.
// npm run e2e:keycloak   (needs Docker, Google Chrome and about 1 GB of free memory). DAF_CONTROLLER_IMAGE uses another image.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { chrome } from './cluster.mjs';

const secret = () => randomBytes(18).toString('hex');
const image = process.env.DAF_CONTROLLER_IMAGE ?? 'daf-controller:demo';
// Two sites for the browser: a strict cookie does not come along from one to the other.
const home = 'http://daf.localhost:8525', auth = 'http://auth.localhost:8526', client = 'distributed-ai-framework';
const password = secret(), clientSecret = secret(), adminPassword = secret();
const dir = mkdtempSync(join(tmpdir(), 'daf-keycloak-'));
chmodSync(dir, 0o755);
const person = (name, roles) => ({ username: name, enabled: true, email: `${name}@example.com`, emailVerified: true, firstName: name, lastName: 'Example', credentials: [{ type: 'password', value: password }], clientRoles: { [client]: roles } });
writeFileSync(join(dir, 'realm.json'), JSON.stringify({
  realm: 'example', enabled: true, sslRequired: 'none', internationalizationEnabled: true, supportedLocales: ['en', 'fi'], defaultLocale: 'en',
  roles: { client: { [client]: ['viewer', 'auditor', 'operator', 'admin'].map((name) => ({ name })) } },
  users: [person('aino', ['viewer', 'auditor']), person('bo', [])],
  clients: [{
    clientId: client, protocol: 'openid-connect', publicClient: false, secret: clientSecret, standardFlowEnabled: true, directAccessGrantsEnabled: false, frontchannelLogout: false,
    redirectUris: [`${home}/auth/oidc/callback`],
    attributes: { 'pkce.code.challenge.method': 'S256', 'post.logout.redirect.uris': `${home}/`, 'backchannel.logout.url': 'http://controller:8520/auth/oidc/backchannel-logout', 'backchannel.logout.session.required': 'true' },
    protocolMappers: [{ name: 'roles', protocol: 'openid-connect', protocolMapper: 'oidc-usermodel-client-role-mapper', config: { 'usermodel.clientRoleMapping.clientId': client, 'claim.name': `resource_access.${client}.roles`, multivalued: 'true', 'jsonType.label': 'String', 'id.token.claim': 'true' } }],
  }],
}));
const file = join(dir, 'compose.json');
const dbPassword = secret();
writeFileSync(file, JSON.stringify({
  name: 'daf-keycloak',
  services: {
    db: { image: 'postgres:18-alpine', environment: { POSTGRES_PASSWORD: dbPassword }, healthcheck: { test: ['CMD', 'pg_isready', '-U', 'postgres'], interval: '1s', retries: 60 } },
    controller: {
      image, ports: ['127.0.0.1:8525:8520'], depends_on: { db: { condition: 'service_healthy' } },
      environment: { DAF_DATABASE_URL: `postgres://postgres:${dbPassword}@db:5432/postgres`, DAF_SECRET_KEY: randomBytes(32).toString('base64'), DAF_PUBLIC_URL: home,
        OIDC_ISSUER: `${auth}/realms/example`, OIDC_CLIENT_ID: client, OIDC_CLIENT_SECRET: clientSecret, AUTH_LOCAL_LOGIN: 'false' },
    },
    keycloak: {
      image: 'quay.io/keycloak/keycloak:26.8.2', command: ['start-dev', '--import-realm', '--http-port=8526'], ports: ['127.0.0.1:8526:8526'], mem_limit: '1000m',
      // The controller reaches it at the same address as the browser.
      networks: { default: { aliases: ['auth.localhost'] } }, volumes: [`${join(dir, 'realm.json')}:/opt/keycloak/data/import/realm.json:ro`],
      environment: { KC_BOOTSTRAP_ADMIN_USERNAME: 'admin', KC_BOOTSTRAP_ADMIN_PASSWORD: adminPassword, KC_HOSTNAME: auth, JAVA_OPTS_KC_HEAP: '-Xms64m -Xmx420m' },
    },
  },
}));
chmodSync(file, 0o600);
const compose = (...args) => execFileSync('docker', ['compose', '-f', file, ...args], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
const until = async (what, fn, seconds = 180) => {
  for (const end = Date.now() + seconds * 1000; Date.now() < end; await new Promise((r) => setTimeout(r, 500))) if (await fn().catch(() => false)) return;
  throw new Error(`waited in vain for ${what}`);
};
let steps = 0;
const step = async (name, fn) => { await fn(); console.log(`ok ${++steps} - ${name}`); };

let browser;
let page;
try {
  compose('up', '-d', '--wait', 'controller');
  compose('up', '-d', 'keycloak');
  await until('Keycloak', async () => (await fetch(`${auth}/realms/example/.well-known/openid-configuration`)).ok);
  const admin = async (method, path, body) => {
    const { access_token: token } = await (await fetch(`${auth}/realms/master/protocol/openid-connect/token`, { method: 'POST', body: new URLSearchParams({ grant_type: 'password', client_id: 'admin-cli', username: 'admin', password: adminPassword }) })).json();
    const res = await fetch(`${auth}/admin/realms/example${path}`, { method, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: body && JSON.stringify(body) });
    assert.ok(res.ok, `${method} ${path}: ${res.status}`);
    return method === 'GET' ? res.json() : null;
  };
  browser = await chrome();
  const context = await browser.newContext({ locale: 'fi-FI' });
  page = await context.newPage();
  const enter = async (p, name) => {
    await p.locator('#username').fill(name);
    await p.locator('#password').fill(password);
    await p.locator('#kc-login').click();
  };

  await step('a page leads straight to the sign-in in the language of the page, and back to the page', async () => {
    await page.goto(`${home}/audit`);
    await page.waitForURL(`${auth}/**`);
    assert.equal(await page.locator('html').getAttribute('lang'), 'fi');
    await enter(page, 'aino');
    await page.waitForURL(`${home}/audit`);
    await page.getByRole('heading', { level: 1, name: 'Tapahtumaloki' }).waitFor();
    await page.getByText('user.create').waitFor();
    const session = (await context.cookies(home)).find((c) => c.name === 'daf_session');
    assert.deepEqual([session.sameSite, session.httpOnly], ['Strict', true]);
  });

  await step('the role comes from Keycloak: an auditor changes nothing', async () => {
    await page.goto(`${home}/profile`);
    await page.getByText(/^Auditoija –/).waitFor();
    assert.equal(await page.getByRole('link', { name: 'Liittäminen' }).count(), 0);
  });

  await step('signing out here ends the session at Keycloak too', async () => {
    await page.getByRole('button', { name: 'Kirjaudu ulos' }).click();
    await page.getByText('Olet kirjautunut ulos.').waitFor();
    assert.equal(page.url(), `${home}/`);
    await page.getByRole('link', { name: 'Kirjaudu: kertakirjautuminen' }).click();
    await page.locator('#password').waitFor(); // asks again
  });

  await step('a new role is in use after the next sign-in', async () => {
    const [{ id }] = await admin('GET', '/users?username=aino');
    const [{ id: app }] = await admin('GET', `/clients?clientId=${client}`);
    await admin('POST', `/users/${id}/role-mappings/clients/${app}`, [await admin('GET', `/clients/${app}/roles/admin`)]);
    await enter(page, 'aino');
    await page.getByRole('link', { name: 'Käyttäjät ja tunnisteet' }).click();
    await page.getByText('Käyttäjät lisätään ja poistetaan kirjautumispalvelussa.', { exact: false }).waitFor();
    await page.getByRole('link', { name: 'Liittäminen' }).waitFor();
  });

  await step('a session that is ended in Keycloak ends here at once, also on the open page', async () => {
    const [{ id }] = await admin('GET', '/users?username=aino');
    await admin('POST', `/users/${id}/logout`);
    await page.locator('#password').waitFor({ timeout: 10_000 });
  });

  await step('someone without a role is told so, and gets no session', async () => {
    const other = await (await browser.newContext({ locale: 'en-GB' })).newPage();
    await other.goto(`${home}/`);
    const answer = other.waitForResponse((r) => r.url().startsWith(`${home}/auth/oidc/callback`));
    await enter(other, 'bo');
    assert.equal((await answer).status(), 403);
    await other.getByText('You do not have access to this application. Ask your administrator.').waitFor();
    assert.equal((await other.context().cookies(home)).some((c) => c.name === 'daf_session'), false);
  });
  console.log(compose('stats', '--no-stream', '--format', '{{.Name}} {{.MemUsage}}').trim());
  assert.ok(!/eyJ/.test(compose('logs', 'controller')), 'the log has a token');
  console.log(`${steps} tests with Keycloak passed`);
} catch (e) {
  console.error(e.stderr ?? e);
  console.error('at', page?.url().split('?')[0]);
  try { console.error(compose('logs', '--tail', '15', 'controller')); } catch { /* it has not started */ }
  if (process.env.DAF_E2E_PICTURE) await page?.screenshot({ path: process.env.DAF_E2E_PICTURE });
  process.exitCode = 1;
} finally {
  await browser?.close();
  compose('down', '--volumes');
  rmSync(dir, { recursive: true, force: true });
}
