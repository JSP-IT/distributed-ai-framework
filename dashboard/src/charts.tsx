import { useEffect, useId, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react';
import { useI18n } from './i18n/index.tsx';

// Small charts drawn as SVG. Every one has a tooltip that also follows the arrow keys, and a table with all values.

export interface Series {
  label: string;
  /** Slot of the categorical palette in styles.css. The colour belongs to the measure, not to its place in the chart. */
  slot: 1 | 2 | 3 | 'good' | 'critical' | 'warning';
  values: (number | null)[];
}

interface Props {
  title: string;
  at: string[]; // the times of the values
  series: Series[];
  format: (n: number) => string;
  /** Top of the scale when it is known, for example 100 %. */
  max?: number;
  limit?: { label: string; value: number };
  kind?: 'line' | 'bars';
  days?: boolean;
}

/** The width of an element, also after it changes. */
export function useWidth() {
  const ref = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(560);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const o = new ResizeObserver(([e]) => e && setWidth(Math.max(220, Math.round(e.contentRect.width))));
    o.observe(el);
    return () => o.disconnect();
  }, []);
  return [ref, width] as const;
}

/** A round number at or above the highest value. */
export function niceMax(v: number): number {
  if (v <= 0) return 1;
  const p = 10 ** Math.floor(Math.log10(v));
  for (const m of [1, 2, 2.5, 5, 10]) if (v <= m * p) return m * p;
  return 10 * p;
}

/** The path of a line; it breaks where values are missing. */
export function linePath(points: ([number, number] | null)[]): string {
  let d = '';
  let pen = false;
  for (const p of points) {
    if (p) d += `${pen ? 'L' : 'M'}${p[0].toFixed(1)} ${p[1].toFixed(1)}`;
    pen = p !== null;
  }
  return d;
}

const height = 170;
const pad = { top: 10, right: 12, bottom: 24, left: 46 };

export function Chart({ title, at, series, format, max, limit, kind = 'line', days = false }: Props) {
  const { t, clock, time } = useI18n();
  const [ref, width] = useWidth();
  const [focus, setFocus] = useState<number | null>(null);
  const [table, setTable] = useState(false);
  const id = useId();
  const n = at.length;
  const w = width - pad.left - pad.right;
  const h = height - pad.top - pad.bottom;
  const stacked = (i: number) => series.reduce((a, s) => a + (s.values[i] ?? 0), 0);
  const highest = kind === 'bars' ? Math.max(0, ...at.map((_, i) => stacked(i))) : Math.max(0, ...series.flatMap((s) => s.values.map((v) => v ?? 0)));
  const top = max ?? niceMax(Math.max(highest, limit?.value ?? 0));
  const slot = w / Math.max(1, n);
  const x = (i: number) => pad.left + (kind === 'bars' ? slot * (i + 0.5) : n > 1 ? (w * i) / (n - 1) : w / 2);
  const y = (v: number) => pad.top + h - (Math.min(v, top) / top) * h;
  const ticks = [0, top / 2, top];
  const labels = Math.max(2, Math.min(6, Math.floor(w / 90)));
  const marks = n > 1 ? [...new Set(Array.from({ length: labels }, (_, i) => Math.round((i * (n - 1)) / (labels - 1))))] : n === 1 ? [0] : [];

  const move = (e: PointerEvent<SVGSVGElement>) => {
    const box = e.currentTarget.getBoundingClientRect();
    const px = ((e.clientX - box.left) / box.width) * width - pad.left;
    setFocus(n === 0 ? null : Math.max(0, Math.min(n - 1, kind === 'bars' ? Math.floor(px / slot) : Math.round((px / w) * (n - 1)))));
  };
  const key = (e: KeyboardEvent) => {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[e.key];
    if (step && n > 0) {
      e.preventDefault();
      setFocus((f) => Math.max(0, Math.min(n - 1, (f ?? (step > 0 ? -1 : n)) + step)));
    } else if (e.key === 'Escape') setFocus(null);
  };

  return (
    <figure className="chart" ref={ref}>
      <figcaption>
        <span id={id}>{title}</span>
        <button type="button" className="link" aria-pressed={table} onClick={() => setTable(!table)}>{table ? t('chart.show_chart') : t('chart.show_table')}</button>
      </figcaption>
      {series.length > 1 && (
        <ul className="legend">
          {series.map((s) => <li key={s.label}><span className={`key s-${s.slot} ${kind}`} />{s.label}</li>)}
        </ul>
      )}
      {n === 0 ? (
        <p className="empty">{t('chart.empty')}</p>
      ) : table ? (
        <div className="table-wrap chart-table" tabIndex={0} role="region" aria-label={title}>
          <table>
            <thead><tr><th scope="col">{t('common.time')}</th>{series.map((s) => <th key={s.label} scope="col">{s.label}</th>)}</tr></thead>
            <tbody>
              {at.map((a, i) => <tr key={a}><td>{time(a)}</td>{series.map((s) => <td key={s.label} className="num">{s.values[i] == null ? '–' : format(s.values[i]!)}</td>)}</tr>).reverse()}
            </tbody>
          </table>
        </div>
      ) : (
        <div className="plot">
          <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-labelledby={id} tabIndex={0} onPointerMove={move} onPointerLeave={() => setFocus(null)} onKeyDown={key} onBlur={() => setFocus(null)}>
            {ticks.map((v) => (
              <g key={v}>
                <line className="grid" x1={pad.left} x2={width - pad.right} y1={y(v)} y2={y(v)} />
                <text className="tick" x={pad.left - 6} y={y(v) + 4} textAnchor="end">{format(v)}</text>
              </g>
            ))}
            {marks.map((i) => (
              <text key={i} className="tick" x={x(i)} y={height - 6} textAnchor={kind === 'line' && i === 0 && n > 1 ? 'start' : kind === 'line' && i === n - 1 && n > 1 ? 'end' : 'middle'}>{clock(at[i]!, days)}</text>
            ))}
            {kind === 'bars' &&
              at.map((a, i) => {
                let base = 0;
                const bw = Math.max(1, Math.min(24, slot - 2));
                return series.map((s) => {
                  const v = s.values[i] ?? 0;
                  if (v === 0) return null;
                  const y1 = y(base);
                  base += v;
                  const y2 = y(base);
                  return <rect key={a + s.label} className={`fill s-${s.slot}${focus === i ? ' on' : ''}`} x={x(i) - bw / 2} width={bw} y={y2} height={Math.max(1, y1 - y2 - (y2 > pad.top && y1 < pad.top + h ? 2 : 0))} rx={Math.min(2, bw / 4)} />;
                });
              })}
            {limit && <line className="limit" x1={pad.left} x2={width - pad.right} y1={y(limit.value)} y2={y(limit.value)} />}
            {limit && <text className="tick" x={width - pad.right} y={y(limit.value) - 5} textAnchor="end">{limit.label}: {format(limit.value)}</text>}
            {kind === 'line' && focus !== null && <line className="cross" x1={x(focus)} x2={x(focus)} y1={pad.top} y2={pad.top + h} />}
            {kind === 'line' &&
              series.map((s) => {
                const points = s.values.map((v, i): [number, number] | null => (v === null ? null : [x(i), y(v)]));
                const at1 = focus === null ? null : points[focus];
                const last = points.at(-1);
                const dot = at1 ?? (focus === null ? last : null);
                return (
                  <g key={s.label}>
                    {series.length === 1 && points.every(Boolean) && n > 1 && <path className={`area s-${s.slot}`} d={`${linePath(points)}L${x(n - 1)} ${y(0)}L${x(0)} ${y(0)}Z`} />}
                    <path className={`line s-${s.slot}`} d={linePath(points)} />
                    {dot && <circle className={`dot s-${s.slot}`} cx={dot[0]} cy={dot[1]} r={4} />}
                  </g>
                );
              })}
          </svg>
          {focus !== null && at[focus] && (
            <div className={`tip${x(focus) > width / 2 ? ' left' : ''}`} ref={(el) => { if (el) el.style.left = `${(x(focus) / width) * 100}%`; }} role="status">
              <span>{time(at[focus])}</span>
              {series.map((s) => (
                <span key={s.label}><span className={`key s-${s.slot} line`} /><strong>{s.values[focus] == null ? '–' : format(s.values[focus]!)}</strong> {s.label}</span>
              ))}
            </div>
          )}
        </div>
      )}
    </figure>
  );
}

/** Horizontal bars of one measure, for example the tasks of each node. */
export function Bars({ title, items, format }: { title: string; items: { label: string; value: number }[]; format: (n: number) => string }) {
  const top = Math.max(1, ...items.map((i) => i.value));
  return (
    <figure className="chart">
      <figcaption><span>{title}</span></figcaption>
      <ul className="hbars">
        {items.map((i) => (
          <li key={i.label}>
            <span className="hbar-label">{i.label}</span>
            <svg className="hbar" preserveAspectRatio="none" viewBox="0 0 100 10" aria-hidden="true"><rect className="fill s-1" width={(i.value / top) * 100} height="10" /></svg>
            <span className="num">{format(i.value)}</span>
          </li>
        ))}
      </ul>
    </figure>
  );
}

/** One whole in parts: the tasks of a stage by status. */
export function Parts({ parts, label }: { parts: { key: string; label: string; value: number }[]; label: string }) {
  const { number } = useI18n();
  const total = parts.reduce((a, p) => a + p.value, 0);
  const shown = parts.filter((p) => p.value > 0);
  let x = 0;
  return (
    <div className="parts">
      <svg viewBox="0 0 1000 8" preserveAspectRatio="none" role="img" aria-label={`${label}: ${shown.map((p) => `${p.label} ${number(p.value)}`).join(', ')}`}>
        <rect className="track" width="1000" height="8" />
        {shown.map((p, i) => {
          const w = (p.value / total) * 1000;
          const from = x;
          x += w;
          return <rect key={p.key} className={`p-${p.key}`} x={from} width={Math.max(2, w - (i < shown.length - 1 ? 4 : 0))} height="8" />;
        })}
      </svg>
      <ul className="legend">
        {shown.map((p) => <li key={p.key}><span className={`key bars p-${p.key}`} />{p.label} {number(p.value)}</li>)}
      </ul>
    </div>
  );
}

/** How full something is. */
export function Meter({ value, max, label }: { value: number; max: number; label: string }) {
  const share = max > 0 ? Math.min(1, value / max) : 0;
  return (
    <svg className="meter" viewBox="0 0 100 6" preserveAspectRatio="none" role="img" aria-label={label}>
      <rect className="track" width="100" height="6" />
      <rect className={share > 0.95 ? 'p-failed' : share > 0.85 ? 'p-partial' : 'p-running'} width={share * 100} height="6" />
    </svg>
  );
}
