import { createContext, useContext, useEffect, useMemo, useState, type ReactNode } from 'react';
import { en, type Key } from './en.ts';
import { fi } from './fi.ts';
import { share, shared } from '../preferences.ts';

export type Language = 'en' | 'fi';
const texts: Record<Language, Record<Key, string>> = { en, fi };
const saved = 'daf-language';

/** Fills a text: {n} is the value, and {n|item|items} is the first word for one and the second for any other number. */
export const t2 = (lang: Language, key: Key, values: Record<string, string | number> = {}) =>
  texts[lang][key].replace(/\{(\w+)(?:\|([^|}]*)\|([^|}]*))?\}/g, (all, name: string, one?: string, many?: string) =>
    one === undefined ? String(values[name] ?? all) : Number(values[name]) === 1 ? one : many!);

function make(lang: Language) {
  const locale = lang === 'fi' ? 'fi-FI' : 'en-GB';
  const number = (n: number, digits = 0) => n.toLocaleString(locale, { maximumFractionDigits: digits });
  const t = (key: Key, values?: Record<string, string | number>) => t2(lang, key, values);
  return {
    lang,
    t,
    /** The text of a code from the API, for example a reason; the code itself when there is no text for it. */
    code: (group: string, code: string) => {
      const k = `${group}.${code}`;
      return k in en ? t(k as Key) : code;
    },
    number,
    /** Who did something: a person by the email address, a program by the name of its token. */
    who: (actor: string) => (actor.startsWith('user:') ? actor.slice(5) : actor.startsWith('token:') ? t('common.by_token', { name: actor.slice(6) }) : actor),
    percent: (n: number) => `${number(n)} %`,
    /** Megabytes as people read them. */
    size: (mb: number) => (mb >= 1024 ? `${number(mb / 1024, mb >= 10_240 ? 0 : 1)} ${lang === 'fi' ? 'Gt' : 'GB'}` : `${number(mb)} ${lang === 'fi' ? 'Mt' : 'MB'}`),
    duration: (ms: number) => {
      if (ms < 1000) return `${number(ms)} ms`;
      const s = ms / 1000;
      if (s < 60) return `${number(s, 1)} s`;
      if (s < 3600) return `${Math.floor(s / 60)} min ${Math.round(s % 60)} s`;
      return `${Math.floor(s / 3600)} h ${Math.round((s % 3600) / 60)} min`;
    },
    time: (iso: string | null | undefined) =>
      iso ? new Date(iso).toLocaleString(locale, { day: 'numeric', month: 'numeric', year: 'numeric', hour: '2-digit', minute: '2-digit' }) : '–',
    clock: (iso: string | Date, days = false) =>
      new Date(iso).toLocaleString(locale, days ? { day: 'numeric', month: 'numeric' } : { hour: '2-digit', minute: '2-digit' }),
  };
}

export type I18n = ReturnType<typeof make>;
type Setters = {
  /** The person's own choice on this page. */
  setLang: (l: Language) => void;
  /** Takes a language that was chosen elsewhere. */
  followLang: (l: Language) => void;
};
const Context = createContext<I18n & Setters>({ ...make('en'), setLang: () => {}, followLang: () => {} });
export const useI18n = () => useContext(Context);

export function initialLanguage(): Language {
  const s = shared().language ?? localStorage.getItem(saved) ?? navigator.language.slice(0, 2);
  return s === 'fi' ? 'fi' : 'en';
}

export function I18nProvider({ children }: { children: ReactNode }) {
  const [lang, followLang] = useState(initialLanguage);
  useEffect(() => {
    localStorage.setItem(saved, lang);
    document.documentElement.lang = lang;
  }, [lang]);
  const value = useMemo(() => ({ ...make(lang), followLang, setLang: (l: Language) => { followLang(l); share({ language: l }); } }), [lang]);
  return <Context value={value}>{children}</Context>;
}
