export type Theme = 'system' | 'light' | 'dark';
const key = 'daf-theme';

export function savedTheme(): Theme {
  const t = localStorage.getItem(key);
  return t === 'light' || t === 'dark' ? t : 'system';
}

/** The style sheet follows the operating system unless the page has a theme of its own. */
export function applyTheme(t: Theme = savedTheme()) {
  if (t === 'system') {
    localStorage.removeItem(key);
    delete document.documentElement.dataset.theme;
  } else {
    localStorage.setItem(key, t);
    document.documentElement.dataset.theme = t;
  }
}
