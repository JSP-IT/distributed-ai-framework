import { useNavigate } from 'react-router';
import type { Node } from './api.ts';
import { useWidth } from './charts.tsx';
import { useI18n } from './i18n/index.tsx';

export type NodeState = 'offline' | 'working' | 'ready' | 'refusing';

export function nodeState(n: Node): NodeState {
  if (!n.connected) return 'offline';
  if (n.runningTasks > 0) return 'working';
  return n.nodeStatus?.accepting ? 'ready' : 'refusing';
}

const box = { w: 176, h: 58, gap: 16 };

/** Places the nodes in rows below the controller. */
export function layout(count: number, width: number) {
  const w = Math.min(box.w, Math.floor((width - box.gap) / 2) - 1); // two beside each other on a phone
  const perRow = Math.max(1, Math.floor((width + box.gap) / (w + box.gap)));
  const rows = Math.ceil(count / perRow);
  const places = Array.from({ length: count }, (_, i) => {
    const row = Math.floor(i / perRow);
    const inRow = row === rows - 1 ? count - row * perRow : perRow;
    const left = (width - (inRow * w + (inRow - 1) * box.gap)) / 2;
    return { x: left + (i % perRow) * (w + box.gap), y: 120 + row * (box.h + 34) };
  });
  return { w, places, height: count ? 120 + rows * (box.h + 34) - 20 : 90 };
}

const shown = 24;

/** Shortens a name to what fits in a box; the whole name is in the tooltip and in the label. */
export function fit(name: string, w: number) {
  const room = Math.floor((w - 34) / 7.2);
  return name.length > room ? name.slice(0, room - 1).trimEnd() + '…' : name;
}

/** Who is connected to the controller now. Every connection starts from the node, over mutual TLS. */
export function Topology({ nodes }: { nodes: Node[] }) {
  const { t, number, percent } = useI18n();
  const go = useNavigate();
  const [ref, room] = useWidth();
  const width = Math.min(760, room);
  const list = nodes.slice(0, shown);
  const { w, places, height } = layout(list.length, width);
  return (
    <div className="topology" ref={ref}>
      <svg viewBox={`0 0 ${width} ${height}`} role="group" aria-label={t('overview.topology')}>
        {list.map((n, i) => {
          const p = places[i]!;
          const cx = p.x + w / 2;
          return <path key={n.id} className={`wire ${nodeState(n)}`} d={`M${width / 2} 62C${width / 2} 96 ${cx} ${p.y - 34} ${cx} ${p.y}`} />;
        })}
        <g className="hub">
          <rect x={width / 2 - 100} y={10} width={200} height={52} rx={10} />
          <text x={width / 2} y={33} textAnchor="middle" className="strong">{t('overview.controller')}</text>
          <text x={width / 2} y={50} textAnchor="middle">{t('overview.connected', { n: nodes.filter((n) => n.connected).length })}</text>
        </g>
        {list.map((n, i) => {
          const p = places[i]!;
          const state = nodeState(n);
          const open = () => void go(`/nodes/${n.id}`);
          return (
            <g key={n.id} className={`spot ${state}`} transform={`translate(${p.x} ${p.y})`} role="link" tabIndex={0} onClick={open} onKeyDown={(e) => { if (e.key === 'Enter') open(); }}
              aria-label={`${n.name}: ${t(`node_state.${state}`)}`}>
              <title>{n.name}</title>
              <rect width={w} height={box.h} rx={8} />
              <circle cx={16} cy={20} r={5} />
              <text x={28} y={24} className="strong">{fit(n.name, w)}</text>
              <text x={16} y={45}>
                {n.connected ? `${t(`node_state.${state}`)} · ${number(n.runningTasks)}/${number(n.limits?.maxConcurrentTasks ?? 0)} · ${percent(n.nodeStatus?.cpuPercent ?? 0)}` : t('node_state.offline')}
              </text>
            </g>
          );
        })}
      </svg>
      {nodes.length === 0 && <p className="empty">{t('nodes.empty')}</p>}
      {nodes.length > shown && <p className="quiet-text">{t('overview.more_nodes', { n: nodes.length - shown })}</p>}
    </div>
  );
}
