import { useState, type FormEvent } from 'react';
import { call, useAct } from '../api.ts';
import { useI18n } from '../i18n/index.tsx';
import { Choice, Failure, Field } from '../ui.tsx';

export function Login() {
  const { t, lang, setLang } = useI18n();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const login = useAct(() => call('POST', '/auth/login', { email, password }));
  const submit = (e: FormEvent) => {
    e.preventDefault();
    login.mutate();
  };
  return (
    <main className="login">
      <form className="card" onSubmit={submit}>
        <div className="login-brand"><img src="/favicon.svg" alt="" width="44" height="44" /><h1>{t('app.name')}</h1></div>
        <p className="quiet-text">{t('login.intro')}</p>
        <Failure error={login.error} />
        <Field label={t('login.email')}>{(id) => <input id={id} type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} />}</Field>
        <Field label={t('login.password')}>{(id) => <input id={id} type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />}</Field>
        <button type="submit" className="primary" disabled={login.isPending}>{t('login.submit')}</button>
        <Choice label={t('profile.language')} value={lang} onChange={setLang} options={[['en', 'English'], ['fi', 'Suomi']]} />
      </form>
    </main>
  );
}
