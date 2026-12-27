import { useState, type FormEvent } from 'react';
import { call, useAct, useGet, useList, type ApiToken, type SignInMethods, type User } from '../api.ts';
import { useMe } from '../App.tsx';
import { useI18n, type Language } from '../i18n/index.tsx';
import { chooseTheme, useTheme } from '../theme.ts';
import { Card, Choice, ConfirmButton, Facts, Failure, Field, Loaded, Page, Secret, Table } from '../ui.tsx';
import { classes } from './Nodes.tsx';

const roles = ['viewer', 'auditor', 'operator', 'admin'] as const;

/** An auditor sees the same lists without anything to change. */
export function AccessPage() {
  const { t, code, time } = useI18n();
  const { me, admin } = useMe();
  const users = useList<User>('/users');
  const tokens = useList<ApiToken>('/tokens');
  const passwords = useGet<SignInMethods>('/auth/methods', 600_000).data?.password;
  const blankUser = { email: '', displayName: '', role: 'viewer', password: '', language: 'en' };
  const [user, setUser] = useState(blankUser);
  const blankToken = { name: '', role: 'operator', maxClassification: 'internal', expiresInDays: 365 };
  const [token, setToken] = useState(blankToken);
  const addUser = useAct(() => call('POST', '/users', user), () => setUser(blankUser));
  const change = useAct(({ id, ...c }: { id: string; role?: string; disabled?: boolean }) => call('PATCH', `/users/${id}`, c));
  const addToken = useAct(() => call<{ token: string }>('POST', '/tokens', token), () => setToken(blankToken));
  const drop = useAct((id: string) => call('DELETE', `/tokens/${id}`));
  return (
    <Page title={t('nav.access')}>
      <Card title={t('access.users')}>
        <Failure error={change.error} />
        <Loaded query={{ data: users.items, error: users.error }}>
          {(list) => (
            <Table label={t('access.users')} head={[t('common.name'), t('login.email'), t('access.role'), t('access.last'), '']}>
              {list.map((u) => (
                <tr key={u.id}>
                  <td>{u.displayName}{u.disabled && <span className="hint">{t('access.closed')}</span>}</td><td>{u.email}</td>
                  <td>{!admin ? code('role', u.role) : <select aria-label={`${t('access.role')}: ${u.email}`} value={u.role} disabled={u.id === me.id} onChange={(e) => change.mutate({ id: u.id, role: e.target.value })}>{roles.map((r) => <option key={r} value={r}>{code('role', r)}</option>)}</select>}{u.singleSignOn && <span className="hint">{t('access.managed')}</span>}</td>
                  <td>{time(u.lastLoginAt)}</td>
                  <td>{admin && u.id !== me.id && (u.disabled ? <button type="button" onClick={() => change.mutate({ id: u.id, disabled: false })}>{t('access.open')}</button>
                    : <ConfirmButton label={t('access.close')} text={t('access.close_text', { name: u.email })} onYes={() => change.mutate({ id: u.id, disabled: true })} />)}</td>
                </tr>
              ))}
            </Table>
          )}
        </Loaded>
        {admin && users.items?.some((u) => u.singleSignOn) && <p className="quiet-text">{t('access.managed_note')}</p>}
        {admin && passwords === false && <p className="quiet-text">{t('access.only_sso')}</p>}
        {admin && passwords && <details>
          <summary>{t('access.add_user')}</summary>
          <form onSubmit={(e: FormEvent) => { e.preventDefault(); addUser.mutate(); }}>
            <div className="fields">
              <Field label={t('login.email')}>{(id) => <input id={id} type="email" required autoComplete="off" value={user.email} onChange={(e) => setUser({ ...user, email: e.target.value })} />}</Field>
              <Field label={t('common.name')}>{(id) => <input id={id} required value={user.displayName} onChange={(e) => setUser({ ...user, displayName: e.target.value })} />}</Field>
              <Field label={t('access.role')} hint={t(`access.${user.role as 'viewer'}`)}>{(id) => <select id={id} value={user.role} onChange={(e) => setUser({ ...user, role: e.target.value })}>{roles.map((r) => <option key={r} value={r}>{code('role', r)}</option>)}</select>}</Field>
              <Field label={t('login.password')} hint={t('access.password_hint')}>{(id) => <input id={id} type="password" required minLength={12} autoComplete="new-password" value={user.password} onChange={(e) => setUser({ ...user, password: e.target.value })} />}</Field>
            </div>
            <Failure error={addUser.error} />
            <button type="submit" className="primary" disabled={addUser.isPending}>{t('access.add_user')}</button>
          </form>
        </details>}
      </Card>
      <Card title={t('access.tokens')}>
        <p className="quiet-text">{t('access.tokens_note')}</p>
        <Failure error={drop.error} />
        <Loaded query={{ data: tokens.items, error: tokens.error }} empty={t('access.no_tokens')}>
          {(list) => (
            <Table label={t('access.tokens')} head={[t('common.name'), t('access.role'), t('limit.maxClassification'), t('enrollment.expires'), t('access.used'), '']}>
              {list.map((k) => (
                <tr key={k.id}>
                  <td>{k.name}{k.revokedAt && <span className="hint">{t('token.revoked')}</span>}</td><td>{code('role', k.role)}</td><td>{code('class', k.maxClassification)}</td><td>{k.expiresAt ? time(k.expiresAt) : t('access.never')}</td><td>{time(k.lastUsedAt)}</td>
                  <td>{admin && !k.revokedAt && <ConfirmButton label={t('common.revoke')} text={t('access.revoke_text', { name: k.name })} onYes={() => drop.mutate(k.id)} />}</td>
                </tr>
              ))}
            </Table>
          )}
        </Loaded>
        {addToken.data && <Secret value={addToken.data.token} note={t('access.token_note')} />}
        {admin && <details>
          <summary>{t('access.add_token')}</summary>
          <form onSubmit={(e: FormEvent) => { e.preventDefault(); addToken.mutate(); }}>
            <div className="fields">
              <Field label={t('common.name')} hint={t('access.token_name')}>{(id) => <input id={id} required maxLength={100} value={token.name} onChange={(e) => setToken({ ...token, name: e.target.value })} />}</Field>
              <Field label={t('access.role')} hint={t(`access.${token.role as 'viewer'}`)}>{(id) => <select id={id} value={token.role} onChange={(e) => setToken({ ...token, role: e.target.value })}>{roles.map((r) => <option key={r} value={r}>{code('role', r)}</option>)}</select>}</Field>
              <Field label={t('limit.maxClassification')}>{(id) => <select id={id} value={token.maxClassification} onChange={(e) => setToken({ ...token, maxClassification: e.target.value })}>{classes.map((c) => <option key={c} value={c}>{code('class', c)}</option>)}</select>}</Field>
              <Field label={t('access.days')} hint={t('access.days_hint')}>{(id) => <input id={id} type="number" min={0} max={3650} value={token.expiresInDays} onChange={(e) => setToken({ ...token, expiresInDays: Number(e.target.value) })} />}</Field>
            </div>
            <Failure error={addToken.error} />
            <button type="submit" className="primary" disabled={addToken.isPending}>{t('access.add_token')}</button>
          </form>
        </details>}
      </Card>
    </Page>
  );
}

export function ProfilePage() {
  const { t, code, lang, setLang } = useI18n();
  const { me } = useMe();
  const theme = useTheme();
  const save = useAct((l: Language) => call('PATCH', '/me', { language: l }));
  return (
    <Page title={t('nav.profile')}>
      <Card>
        <Facts items={[[t('common.name'), me.displayName], [t('login.email'), me.email], [t('access.role'), `${code('role', me.role)} – ${t(`access.${me.role}`)}`], [t('limit.maxClassification'), code('class', me.maxClassification)]]} />
        <div className="field"><span>{t('profile.language')}</span><Choice label={t('profile.language')} value={lang} onChange={(l) => { setLang(l); save.mutate(l); }} options={[['en', 'English'], ['fi', 'Suomi']]} /></div>
        <div className="field"><span>{t('profile.theme')}</span><Choice label={t('profile.theme')} value={theme} onChange={chooseTheme} options={[['system', t('profile.system')], ['light', t('profile.light')], ['dark', t('profile.dark')]]} /></div>
        <Failure error={save.error} />
      </Card>
    </Page>
  );
}
