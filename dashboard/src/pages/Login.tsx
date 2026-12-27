import { useEffect, useState, type FormEvent } from 'react';
import { ApiError, call, useAct, useGet, type SignInMethods } from '../api.ts';
import { useI18n } from '../i18n/index.tsx';
import { Choice, Failure, Field } from '../ui.tsx';

/** Why the way through the sign-in service did not lead in. The controller puts the reason into the page. */
function takeProblem() {
  const tag = document.querySelector<HTMLMetaElement>('meta[name="signin-problem"]');
  if (!tag) return null;
  tag.remove();
  history.replaceState(null, '', '/'); // the address has a code that works only once
  return new ApiError(403, tag.content, tag.content);
}

/** The beginning of single sign-on, which returns to the page that the person wanted. */
export function signOnPath(lang: string, auto = false) {
  const next = location.pathname + location.search;
  return `/auth/oidc/login?${new URLSearchParams({ next, ui_locales: lang, ...(auto && { auto: '1' }) })}`;
}

export function Login() {
  const { t, lang, setLang } = useI18n();
  const [problem] = useState(takeProblem);
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const methods = useGet<SignInMethods>('/auth/methods', 600_000);
  const login = useAct(() => call('POST', '/auth/login', { email, password }));
  const ways = methods.data ?? (methods.error ? { password: true, singleSignOn: false, providerName: '', signedOut: false, redirect: false } : null);
  const leave = !!ways?.redirect && !problem;
  useEffect(() => {
    if (leave) location.replace(signOnPath(lang, true));
  }, [leave, lang]);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    login.mutate();
  };
  if (!ways || leave) return <main className="login"><p role="status">{t('common.loading')}</p></main>;
  return (
    <main className="login">
      <form className="card" onSubmit={submit}>
        <div className="login-brand"><img src="/favicon.svg" alt="" width="44" height="44" /><h1>{t('app.name')}</h1></div>
        {ways.signedOut && !problem && !login.error ? <p className="message good" role="status">{t('login.signed_out')}</p> : <p className="quiet-text">{t('login.intro')}</p>}
        <Failure error={login.error ?? problem} />
        {ways.singleSignOn && <a className={ways.password ? 'button' : 'button primary'} href={signOnPath(lang)}>{t('login.sso', { name: ways.providerName || t('login.sso_default') })}</a>}
        {ways.password && (
          <>
            <Field label={t('login.email')}>{(id) => <input id={id} type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} />}</Field>
            <Field label={t('login.password')}>{(id) => <input id={id} type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />}</Field>
            <button type="submit" className="primary" disabled={login.isPending}>{t('login.submit')}</button>
          </>
        )}
        <Choice label={t('profile.language')} value={lang} onChange={setLang} options={[['en', 'English'], ['fi', 'Suomi']]} />
      </form>
    </main>
  );
}
