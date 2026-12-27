import { createContext, useContext, useEffect, useEffectEvent, useState } from 'react';
import { NavLink, Navigate, Outlet, Route, Routes, useLocation } from 'react-router';
import { useQueryClient, type QueryClient } from '@tanstack/react-query';
import { ApiError, call, useGet, useLive, type Me, type Overview } from './api.ts';
import { I18nProvider, useI18n } from './i18n/index.tsx';
import type { Key } from './i18n/en.ts';
import { onReturn, shared } from './preferences.ts';
import { applyTheme } from './theme.ts';
import { Failure } from './ui.tsx';
import { Login } from './pages/Login.tsx';
import { OverviewPage } from './pages/Overview.tsx';
import { NodePage, NodesPage } from './pages/Nodes.tsx';
import { EnrollmentPage } from './pages/Enrollment.tsx';
import { ModelsPage } from './pages/Models.tsx';
import { JobPage, JobsPage } from './pages/Jobs.tsx';
import { NewJobPage } from './pages/NewJob.tsx';
import { HistoryPage, QueuePage } from './pages/Queue.tsx';
import { PerformancePage } from './pages/Performance.tsx';
import { WorkloadPage, WorkloadsPage } from './pages/Workloads.tsx';
import { AuditPage, NotificationsPage } from './pages/Records.tsx';
import { AccessPage, ProfilePage } from './pages/Access.tsx';

const MeContext = createContext<Me | null>(null);

/**
 * The signed-in person and what the role lets them do. The controller checks the same again. The roles are not steps of
 * a ladder: an auditor reads the administration but does nothing that an operator does.
 */
export function useMe() {
  const me = useContext(MeContext)!;
  const admin = me.role === 'admin';
  return { me, operator: admin || me.role === 'operator', auditor: admin || me.role === 'auditor', admin };
}

export function App() {
  return (
    <I18nProvider>
      <Gate />
    </I18nProvider>
  );
}

function Gate() {
  const me = useGet<Me>('/me', 60_000);
  const { t, lang, followLang } = useI18n();
  const client = useQueryClient();
  const person = me.data?.id;
  const language = me.data?.language;
  useEffect(() => {
    if (!shared().language && (language === 'fi' || language === 'en')) followLang(language);
  }, [language, followLang]);
  // A language that was chosen in another application is saved for the person too, once after signing in and once when it
  // changes, so that two browsers with different choices do not keep correcting each other.
  const [changes, setChanges] = useState(0);
  const save = useEffectEvent(() => {
    const chosen = shared().language;
    if (person && chosen && chosen !== language)
      call('PATCH', '/me', { language: chosen }).then(() => client.invalidateQueries({ queryKey: ['me'] }), () => {}); // the next sign-in tries again
  });
  useEffect(() => save(), [person, changes]);
  const follow = useEffectEvent(() => {
    const { language: chosen, theme } = shared();
    if (theme) applyTheme(theme);
    if (chosen && chosen !== lang) {
      followLang(chosen);
      setChanges(changes + 1);
    }
  });
  useEffect(() => onReturn(() => follow()), []);
  if (me.error instanceof ApiError && me.error.status === 401) return <Login />;
  if (!me.data) return <main className="login">{me.error ? <Failure error={me.error} /> : <p role="status">{t('common.loading')}</p>}</main>;
  return (
    <MeContext value={me.data}>
      <Pages />
    </MeContext>
  );
}

const menu: { title: Key; items: [string, Key, ('admin' | 'auditor')?][] }[] = [
  { title: 'nav.cluster', items: [['/', 'nav.overview'], ['/nodes', 'nav.nodes'], ['/enrollment', 'nav.enrollment', 'admin'], ['/models', 'nav.models']] },
  { title: 'nav.work', items: [['/jobs', 'nav.jobs'], ['/queue', 'nav.queue'], ['/history', 'nav.history'], ['/performance', 'nav.performance'], ['/workloads', 'nav.workloads']] },
  { title: 'nav.administration', items: [['/notifications', 'nav.notifications'], ['/access', 'nav.access', 'auditor'], ['/audit', 'nav.audit', 'auditor']] },
];

/** Ends the session here and, when it came from single sign-on, at the sign-in service too. */
async function signOut(client: QueryClient) {
  const end = await call<{ location: string } | undefined>('POST', '/auth/logout').catch(() => undefined);
  if (end) location.assign(end.location);
  else await client.resetQueries();
}

function Layout() {
  const { t } = useI18n();
  const { me, ...may } = useMe();
  const { pathname } = useLocation();
  const [open, setOpen] = useState(false);
  const client = useQueryClient();
  const overview = useGet<Overview>('/overview').data;
  const counts: Record<string, number | undefined> = { '/notifications': overview?.openNotifications, '/enrollment': overview?.pendingEnrollments };
  useLive(true);
  useEffect(() => {
    setOpen(false);
    window.scrollTo(0, 0);
  }, [pathname]);
  return (
    <div className="shell">
      <a className="skip" href="#content">{t('nav.skip')}</a>
      <div className="side">
        <div className="brand">
          <img src="/favicon.svg" alt="" width="30" height="30" />
          <span>{t('app.name')}</span>
          <button type="button" className="menu" aria-expanded={open} aria-controls="nav" onClick={() => setOpen(!open)}>{t('nav.menu')}</button>
        </div>
        <nav id="nav" className={open ? 'open' : ''} aria-label={t('nav.menu')}>
          {menu.map((g) => (
            <div key={g.title}>
              <h2>{t(g.title)}</h2>
              <ul>
                {g.items.filter(([, , role]) => !role || may[role]).map(([to, label]) => (
                  <li key={to}>
                    <NavLink to={to} end={to === '/'}>
                      {t(label)}
                      {counts[to] ? <span className="count" aria-label={t('nav.waiting', { n: counts[to] })}>{counts[to]}</span> : null}
                    </NavLink>
                  </li>
                ))}
              </ul>
            </div>
          ))}
          <div className="who">
            <NavLink to="/profile">{me.displayName || me.name}</NavLink>
            <button type="button" className="link" onClick={() => void signOut(client)}>{t('nav.logout')}</button>
          </div>
        </nav>
      </div>
      <main id="content" tabIndex={-1}><Outlet /></main>
    </div>
  );
}

function Pages() {
  const { admin, auditor, operator } = useMe();
  return (
    <Routes>
      <Route element={<Layout />}>
        <Route index element={<OverviewPage />} />
        <Route path="nodes" element={<NodesPage />} />
        <Route path="nodes/:id" element={<NodePage />} />
        <Route path="models" element={<ModelsPage />} />
        <Route path="jobs" element={<JobsPage />} />
        {operator && <Route path="jobs/new" element={<NewJobPage />} />}
        <Route path="jobs/:id" element={<JobPage />} />
        <Route path="queue" element={<QueuePage />} />
        <Route path="history" element={<HistoryPage />} />
        <Route path="performance" element={<PerformancePage />} />
        <Route path="workloads" element={<WorkloadsPage />} />
        <Route path="workloads/:name/:version" element={<WorkloadPage />} />
        <Route path="notifications" element={<NotificationsPage />} />
        <Route path="profile" element={<ProfilePage />} />
        {admin && <Route path="enrollment" element={<EnrollmentPage />} />}
        {auditor && <Route path="access" element={<AccessPage />} />}
        {auditor && <Route path="audit" element={<AuditPage />} />}
        <Route path="*" element={<Navigate to="/" replace />} />
      </Route>
    </Routes>
  );
}
