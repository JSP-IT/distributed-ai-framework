// @vitest-environment-options {"url": "http://daf.workbench.localhost/"}
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router';
import { App } from '../src/App.tsx';
import { linePath, niceMax } from '../src/charts.tsx';
import { en } from '../src/i18n/en.ts';
import { fi } from '../src/i18n/fi.ts';
import { fit, layout } from '../src/topology.tsx';
import { t2 } from '../src/i18n/index.tsx';
import { applyTheme } from '../src/theme.ts';
import { textItems } from '../src/pages/NewJob.tsx';
import { brief, totals } from '../src/pages/Jobs.tsx';

describe('texts', () => {
  it('have the same keys and the same values to fill in both languages', () => {
    expect(Object.keys(fi)).toEqual(Object.keys(en));
    const holes = (s: string) => [...s.matchAll(/\{\w+\}/g)].map((m) => m[0]).sort();
    for (const [k, v] of Object.entries(en)) {
      expect(v.trim(), k).not.toBe('');
      expect(holes(fi[k as keyof typeof en]), k).toEqual(holes(v));
    }
  });
});

describe('small calculations', () => {
  it('rounds the top of a scale', () => {
    expect([0, 0.7, 3, 11, 24, 260].map(niceMax)).toEqual([1, 1, 5, 20, 25, 500]);
  });
  it('breaks a line where a value is missing', () => {
    expect(linePath([[0, 1], [1, 2], null, [3, 4]])).toBe('M0.0 1.0L1.0 2.0M3.0 4.0');
  });
  it('places nodes in rows without overlaps', () => {
    for (const width of [760, 330]) {
      const { w, places, height } = layout(9, width);
      for (const [i, a] of places.entries()) {
        expect(a.x).toBeGreaterThanOrEqual(0);
        expect(a.x + w).toBeLessThanOrEqual(width);
        expect(a.y + 58).toBeLessThanOrEqual(height);
        for (const b of places.slice(i + 1)) expect(Math.abs(a.x - b.x) >= w || Math.abs(a.y - b.y) >= 58).toBe(true);
      }
    }
  });
  it('makes items of texts', () => {
    expect(textItems(' a \n\n\n b\nc \n', 'blocks')).toEqual(['a', 'b\nc']);
    expect(textItems('a\r\n\r\nb', 'lines')).toEqual(['a', 'b']);
  });
  it('sums the tasks of the stages and shows the main part of a result', () => {
    expect(totals({ a: { queued: 1, succeeded: 2 }, b: { succeeded: 3 } })).toEqual({ queued: 1, succeeded: 5 });
    expect([brief({ summary: 'S' }), brief({ x: 1 }), brief(null)]).toEqual(['S', '{"x":1}', '']);
  });
});

const node = {
  id: 'n1', name: 'worker-1', status: 'active', labels: {}, policy: {}, connected: true, runningTasks: 1, consentBy: 'a', approvedBy: 'b', enrolledAt: '2026-12-01T10:00:00Z', lastSeenAt: null, revokedAt: null, certificateExpiresAt: null,
  capabilities: { os: { family: 'linux', name: 'Debian', version: '13', kernel: '6' }, cpu: { arch: 'arm64', model: '', logicalCores: 4 }, memoryTotalMb: 4096, handlers: [], runtimes: [] },
  limits: { maxConcurrentTasks: 2 }, nodeStatus: { accepting: true, reasons: [], cpuPercent: 40, memoryAvailableMb: 2048, health: 'healthy' },
};
const answers = (role: string, language = 'en'): Record<string, unknown> => ({
  '/me': { id: 'u', name: 'user:a@example.com', displayName: 'Aino', email: 'a@example.com', role, language, maxClassification: 'internal' },
  '/overview': { nodes: { total: 1, online: 1, accepting: 1 }, resources: { cpuCores: 4, cpuPercent: 40, memoryTotalMb: 4096, memoryAvailableMb: 2048, gpus: 0, gpuMemoryMb: 0, slots: 2, runningTasks: 1 }, tasks: { queued: 0, blocked: 0, running: 1 }, jobs: { open: 1, succeeded: 0, partial: 0, failed: 0 }, openNotifications: 3, pendingEnrollments: 0 },
  '/nodes': { items: [node] },
  '/nodes/n1': node,
  '/users': { items: [{ id: 'x', email: 'b@example.com', displayName: 'Bo', role: 'operator', language: 'en', disabled: false, createdAt: '2026-12-01T10:00:00Z', lastLoginAt: null, singleSignOn: false }] },
  '/tokens': { items: [{ id: 'k', name: 'ci', role: 'operator', maxClassification: 'internal', createdBy: 'user:a@example.com', createdAt: '2026-12-01T10:00:00Z', expiresAt: null, lastUsedAt: null, revokedAt: null }] },
  '/audit': { items: [{ id: 'l', at: '2026-12-01T10:00:00Z', actor: 'user:a@example.com', action: 'login', target: 'u', detail: {}, address: '127.0.0.1' }] },
});

describe('the console', () => {
  let calls: { method: string; path: string; body?: string }[];
  let role: string | null;
  let language: string;
  let methods: Record<string, unknown>;
  let ended: Response | null; // the answer to signing out
  beforeEach(() => {
    calls = [];
    role = 'admin';
    language = 'en';
    methods = { password: true, singleSignOn: false, providerName: '', signedOut: false, redirect: false };
    ended = null;
    vi.stubGlobal('EventSource', class { addEventListener() {} close() {} });
    vi.stubGlobal('scrollTo', () => {});
    vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
      const path = url.replace('/api/v1', '');
      calls.push({ method: init.method!, path, ...(init.body ? { body: init.body as string } : {}) });
      if (path === '/auth/methods') return Response.json(methods);
      if (!role) return Response.json({ code: 'unauthenticated', detail: 'sign in' }, { status: 401 });
      if (path === '/auth/logout' && ended) return ended;
      if (path === '/me' && init.method === 'PATCH') language = (JSON.parse(init.body as string) as { language: string }).language;
      if (init.method !== 'GET') return new Response(null, { status: 204 });
      return Response.json(answers(role, language)[path.split('?')[0]!] ?? { items: [], throughput: [], workloads: [], nodes: [] });
    });
  });
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    localStorage.clear();
    document.cookie = 'workbench_preferences=; Domain=workbench.localhost; Path=/; Max-Age=0';
    document.cookie = 'workbench_preferences=; Path=/; Max-Age=0';
    delete document.documentElement.dataset.theme;
  });
  const open = (path: string) =>
    render(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}><MemoryRouter initialEntries={[path]}><App /></MemoryRouter></QueryClientProvider>);

  it('asks to sign in', async () => {
    role = null;
    open('/');
    fireEvent.change(await screen.findByLabelText('Email address'), { target: { value: 'a@example.com' } });
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'secret' } });
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
    await waitFor(() => expect(calls).toContainEqual({ method: 'POST', path: '/auth/login', body: '{"email":"a@example.com","password":"secret"}' }));
  });

  it('shows the cluster and hides administration from others', async () => {
    role = 'viewer';
    open('/');
    expect(await screen.findByRole('link', { name: 'worker-1: Working' })).toBeTruthy();
    const menu = within(screen.getByRole('navigation'));
    expect(menu.queryByText('Audit log')).toBeNull();
    expect(menu.getByText('3')).toBeTruthy();
    expect(screen.queryByRole('link', { name: 'New job' })).toBeNull();
  });

  it('shows an auditor the administration without anything to change', async () => {
    role = 'auditor';
    open('/access');
    const users = within(await screen.findByRole('region', { name: 'Users' }));
    expect(users.getByText('b@example.com')).toBeTruthy();
    expect(users.getByText('Operator')).toBeTruthy();
    const tokens = within(await screen.findByRole('region', { name: 'API tokens' }));
    expect(tokens.getByText('ci')).toBeTruthy();
    const page = within(screen.getByRole('main'));
    for (const kind of ['button', 'combobox', 'textbox', 'group']) expect(page.queryAllByRole(kind), kind).toEqual([]);
    const menu = within(screen.getByRole('navigation'));
    expect(menu.queryByText('Enrollment')).toBeNull();
    fireEvent.click(menu.getByText('Audit log'));
    expect(await screen.findByText('login')).toBeTruthy();
    for (const [link, button] of [['Jobs', 'New job'], ['Nodes', 'Add a node']] as const) {
      fireEvent.click(menu.getByRole('link', { name: link }));
      await screen.findByRole('heading', { level: 1, name: link });
      expect(screen.queryByRole('link', { name: button })).toBeNull();
    }
    expect(calls.filter((c) => c.method !== 'GET')).toEqual([]);
  });

  it.each(['viewer', 'auditor'])('gives a node page of a %s no actions', async (r) => {
    role = r;
    open('/nodes/n1');
    await screen.findByRole('heading', { level: 1, name: 'worker-1' });
    for (const name of ['Pause', 'Emergency stop', 'Save']) expect(screen.queryByRole('button', { name })).toBeNull();
  });

  describe('with single sign-on', () => {
    let went: string[];
    beforeEach(() => {
      went = [];
      role = null;
      methods = { password: false, singleSignOn: true, providerName: '', signedOut: false, redirect: true };
      const real = window.location;
      const go = (to: string) => void went.push(to);
      vi.stubGlobal('location', { protocol: real.protocol, hostname: real.hostname, pathname: '/jobs/7', search: '?tab=tasks', assign: go, replace: go });
    });
    afterEach(() => document.querySelector('meta[name="signin-problem"]')?.remove());
    const way = '/auth/oidc/login?next=%2Fjobs%2F7%3Ftab%3Dtasks&ui_locales=en';

    it('goes straight to the sign-in service when there is nothing to ask', async () => {
      open('/jobs/7');
      await waitFor(() => expect(went).toEqual([`${way}&auto=1`]));
      expect(screen.queryByRole('button')).toBeNull();
    });

    it('shows one button after signing out', async () => {
      methods = { ...methods, signedOut: true, redirect: false };
      open('/jobs/7');
      expect(await screen.findByText('You have signed out.')).toBeTruthy();
      expect(screen.getByRole('link', { name: 'Sign in with single sign-on' }).getAttribute('href')).toBe(way);
      expect(screen.queryByLabelText('Password')).toBeNull();
      expect(went).toEqual([]);
    });

    it('has both ways when passwords are in use', async () => {
      methods = { ...methods, password: true, redirect: false, providerName: 'Example' };
      open('/');
      expect(await screen.findByRole('link', { name: 'Sign in with Example' })).toBeTruthy();
      expect(screen.getByLabelText('Password')).toBeTruthy();
    });

    it('tells why it did not lead in, and does not go there again', async () => {
      localStorage.setItem('daf-language', 'fi');
      document.head.insertAdjacentHTML('beforeend', '<meta name="signin-problem" content="no_access" />');
      open('/auth/oidc/callback');
      expect((await screen.findByRole('alert')).textContent).toBe('Sinulla ei ole pääsyä tähän sovellukseen. Pyydä sitä ylläpitäjältä.');
      expect(screen.getByRole('link', { name: 'Kirjaudu: kertakirjautuminen' })).toBeTruthy();
      expect(went).toEqual([]);
    });

    it('signs out from the sign-in service too', async () => {
      role = 'admin';
      ended = Response.json({ location: 'https://auth.example.com/logout' });
      open('/');
      fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }));
      await waitFor(() => expect(went).toEqual(['https://auth.example.com/logout']));
    });

    it('people are not added or given passwords here', async () => {
      role = 'admin';
      open('/access');
      expect(await screen.findByText(/People are added and removed in the sign-in service/)).toBeTruthy();
      expect(screen.queryByText('Add a user')).toBeNull();
      expect(screen.getAllByText('Add a token').length).toBeGreaterThan(0);
    });
  });

  describe('with other applications', () => {
    const set = (value: string, domain = 'workbench.localhost') => { document.cookie = `workbench_preferences=${value}&domain=${domain}; Domain=workbench.localhost; Path=/`; };
    const cookie = () => Object.fromEntries(new URLSearchParams(/workbench_preferences=([^;]*)/.exec(document.cookie)?.[1]));
    const saved = () => calls.filter((c) => c.method === 'PATCH' && c.path === '/me').map((c) => c.body);
    const theme = () => document.documentElement.dataset.theme;
    const back = () => fireEvent.focus(window);

    it('alone, everything is as before and no cookie is made', async () => {
      localStorage.setItem('daf-theme', 'dark');
      language = 'fi';
      applyTheme();
      open('/profile');
      fireEvent.click(await screen.findByRole('button', { name: 'Vaalea' })); // the language of the person's account
      fireEvent.click(screen.getByRole('button', { name: 'English' }));
      await screen.findByRole('button', { name: 'Light' });
      back();
      await waitFor(() => expect(saved()).toEqual(['{"language":"en"}']));
      expect([theme(), localStorage.getItem('daf-theme'), localStorage.getItem('daf-language'), document.cookie]).toEqual(['light', 'light', 'en', '']);
    });

    it('the shared choice wins when the page loads, and the language is saved once', async () => {
      localStorage.setItem('daf-theme', 'light');
      localStorage.setItem('daf-language', 'en');
      set('theme=dark&language=fi');
      applyTheme();
      expect(theme()).toBe('dark');
      open('/profile');
      expect((await screen.findByRole('button', { name: 'Tumma' })).getAttribute('aria-pressed')).toBe('true');
      expect(document.documentElement.lang).toBe('fi');
      await waitFor(() => expect(saved()).toEqual(['{"language":"fi"}']));
      back();
      await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path === '/me').length).toBeGreaterThan(1));
      expect(saved()).toHaveLength(1);
    });

    it('a language that the account already has is not saved again', async () => {
      language = 'fi';
      set('language=fi&theme=system');
      open('/profile');
      await screen.findByRole('button', { name: 'Tumma' });
      expect(saved()).toEqual([]);
    });

    it('takes each part by itself and ignores what it does not know', async () => {
      localStorage.setItem('daf-theme', 'light');
      set('language=fi&theme=pink');
      applyTheme();
      role = null;
      open('/');
      expect(await screen.findByRole('button', { name: 'Kirjaudu sisään' })).toBeTruthy();
      expect(theme()).toBe('light');
      cleanup();
      localStorage.clear();
      set('language=sv&theme=dark');
      applyTheme();
      open('/');
      expect(await screen.findByRole('button', { name: 'Sign in' })).toBeTruthy();
      expect(theme()).toBe('dark');
    });

    it.each(['example.com', 'bench.localhost', 'other.workbench.localhost', ''])('ignores the cookie of the domain "%s" and leaves it alone', async (domain) => {
      set('language=fi&theme=dark', domain);
      const before = document.cookie;
      applyTheme();
      open('/profile');
      fireEvent.click(await screen.findByRole('button', { name: 'Light' }));
      expect(theme()).toBe('light');
      expect(document.cookie).toBe(before);
      expect(before).toContain('language=fi');
    });

    it('its own switch tells the others and keeps the other parts', async () => {
      set('language=en&theme=system&later=1');
      open('/profile');
      fireEvent.click(await screen.findByRole('button', { name: 'Dark' }));
      expect(cookie()).toEqual({ language: 'en', theme: 'dark', later: '1', domain: 'workbench.localhost' });
      fireEvent.click(screen.getByRole('button', { name: 'Suomi' }));
      expect(cookie()).toEqual({ language: 'fi', theme: 'dark', later: '1', domain: 'workbench.localhost' });
      await screen.findByRole('button', { name: 'Tumma' });
      await waitFor(() => expect(language).toBe('fi'));
      expect(saved()).toHaveLength(1);
    });

    it('takes a change into use on return, and what was being written stays', async () => {
      set('language=en&theme=light');
      open('/access');
      const email = await screen.findByLabelText<HTMLInputElement>('Email address');
      fireEvent.change(email, { target: { value: 'half@' } });
      set('language=fi&theme=dark');
      back();
      expect((await screen.findByLabelText<HTMLInputElement>('Sähköpostiosoite')).value).toBe('half@');
      expect(screen.getByLabelText('Sähköpostiosoite')).toBe(email);
      expect(theme()).toBe('dark');
      await waitFor(() => expect(saved()).toEqual(['{"language":"fi"}']));
      set('language=en&theme=dark');
      fireEvent(document, new Event('visibilitychange'));
      await screen.findByLabelText('Email address');
      await waitFor(() => expect(language).toBe('en'));
      expect(saved()).toHaveLength(2);
    });
  });

  it('opens the list of jobs with the status that the address has', async () => {
    const asked = () => calls.filter((c) => c.path.startsWith('/jobs?')).at(-1)?.path;
    open('/jobs?status=partial,failed');
    expect((await screen.findByRole('button', { name: 'With failures' })).getAttribute('aria-pressed')).toBe('true');
    expect(asked()).toContain('&status=partial,failed&');
    fireEvent.click(screen.getByRole('button', { name: 'Open' }));
    await waitFor(() => expect(asked()).toContain('&status=queued,running&'));
    fireEvent.click(screen.getByRole('link', { name: 'Jobs' })); // the menu shows all of them again
    await waitFor(() => expect(asked()).toContain('&status=&'));
    cleanup();
    open('/jobs?status=nonsense%26after=x');
    await screen.findByRole('button', { name: 'Open' });
    expect(asked()).toContain('&status=&');
  });

  it('asks before an emergency stop', async () => {
    HTMLDialogElement.prototype.showModal = function () { this.open = true; };
    open('/nodes/n1');
    fireEvent.click(await screen.findByRole('button', { name: 'Emergency stop' }));
    const stop = () => calls.some((c) => c.path === '/nodes/n1/stop');
    expect(stop()).toBe(false);
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Emergency stop' }));
    await waitFor(() => expect(stop()).toBe(true));
  });

  it('sends a limit only when it has been set', async () => {
    open('/nodes/n1');
    fireEvent.change(await screen.findByLabelText('Tasks at the same time'), { target: { value: '3' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save' }));
    await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toBe('{"name":"worker-1","labels":{},"policy":{"maxConcurrentTasks":3}}'));
  });
});

it('a node name is shortened to fit its box', () => {
  expect(fit('Toimiston työasema', 176)).toBe('Toimiston työasema');
  expect(fit('Toimiston työasema', 157)).toBe('Toimiston työase…');
});

it('texts agree with the number in them', () => {
  expect(t2('fi', 'note.tasks_recovered', { tasks: 1, node: 'A' })).toBe('1 tehtävä palasi jonoon koneelta A');
  expect(t2('fi', 'note.tasks_recovered', { tasks: 2, node: 'A' })).toBe('2 tehtävää palasi jonoon koneelta A');
  expect(t2('en', 'jobs.items', { n: 1 })).toBe('1 item');
  expect(t2('en', 'jobs.items', { n: 0 })).toBe('0 items');
});
