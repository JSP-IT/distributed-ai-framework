import { useSyncExternalStore } from 'react';
import { share, shared } from './preferences.ts';

export type Theme = 'system' | 'light' | 'dark';
const key = 'daf-theme';
const listeners = new Set<() => void>();

export function savedTheme(): Theme {
  const t = localStorage.getItem(key);
  return t === 'light' || t === 'dark' ? t : 'system';
}

/** The style sheet follows the operating system unless the page has a theme of its own. A shared choice comes first. */
export function applyTheme(t: Theme = shared().theme ?? savedTheme()) {
  if (t === 'system') {
    localStorage.removeItem(key);
    delete document.documentElement.dataset.theme;
  } else {
    localStorage.setItem(key, t);
    document.documentElement.dataset.theme = t;
  }
  for (const l of listeners) l();
}

/** The person's own choice on this page. */
export function chooseTheme(t: Theme) {
  applyTheme(t);
  share({ theme: t });
}

const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => void listeners.delete(l);
};
export const useTheme = () => useSyncExternalStore(subscribe, savedTheme);
