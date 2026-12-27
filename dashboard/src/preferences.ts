import type { Language } from './i18n/index.tsx';
import type { Theme } from './theme.ts';

/*
 * Several applications under one parent domain can share the language and the appearance through a cookie, which a start
 * page for them makes. This console only follows and updates it, and never makes it: alone nothing changes.
 */
const name = 'workbench_preferences';
const known = { language: ['en', 'fi'], theme: ['system', 'light', 'dark'] } as const;
export type Shared = { language?: Language; theme?: Theme };

/** The cookie's parts, when it is there and belongs to this address or to a parent of it. */
function read(): URLSearchParams | null {
  const found = document.cookie.split('; ').find((c) => c.startsWith(`${name}=`));
  if (!found) return null;
  const parts = new URLSearchParams(found.slice(name.length + 1));
  const domain = parts.get('domain');
  return domain && (location.hostname === domain || location.hostname.endsWith(`.${domain}`)) ? parts : null;
}

const one = <T extends string>(value: string | null | undefined, values: readonly T[]) => values.find((v) => v === value);

/** What has been chosen in any of the applications. A part that is missing or unknown is left out. */
export function shared(): Shared {
  const parts = read();
  const language = one(parts?.get('language'), known.language);
  const theme = one(parts?.get('theme'), known.theme);
  return { ...(language && { language }), ...(theme && { theme }) };
}

/** Tells the other applications what a person chose here. The other parts of the cookie stay as they are. */
export function share(change: Shared) {
  const parts = read();
  if (!parts) return;
  for (const [k, v] of Object.entries(change)) parts.set(k, v);
  document.cookie = `${name}=${parts}; Domain=${parts.get('domain')}; Path=/; Max-Age=31536000; SameSite=Lax${location.protocol === 'https:' ? '; Secure' : ''}`;
}

/** Calls back when the person returns to this page, because the choice can have changed in another one. */
export function onReturn(fn: () => void) {
  const visible = () => { if (document.visibilityState === 'visible') fn(); };
  window.addEventListener('focus', fn);
  document.addEventListener('visibilitychange', visible);
  return () => {
    window.removeEventListener('focus', fn);
    document.removeEventListener('visibilitychange', visible);
  };
}
