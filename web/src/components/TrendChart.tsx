import { useEffect, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { fmtCNY, fmtInt, fmtTime, fmtUSD } from '../lib/format';
import type { HistoryPoint } from '../types';

export type ChartUnit = 'USD' | 'CNY' | 'tokens';

interface ChartPoint {
  at: number;
  value: number;
}

const HEIGHT = 280;
const PAD = { left: 62, right: 14, top: 14, bottom: 28 };

function formatValue(v: number, unit: ChartUnit): string {
  if (unit === 'CNY') return fmtCNY(v);
  if (unit === 'tokens') return fmtInt(v) + ' tokens';
  return fmtUSD(v);
}

function formatAxis(v: number, unit: ChartUnit, span: number): string {
  const digits = span >= 100 ? 0 : span >= 1 ? 2 : 4;
  const text = v.toFixed(digits);
  if (unit === 'CNY') return '¥' + text;
  if (unit === 'tokens') return text;
  return '$' + text;
}

/** Index of the point closest to a timestamp, by binary search. */
function nearestIndex(points: ChartPoint[], t: number): number {
  let lo = 0;
  let hi = points.length - 1;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (points[mid].at < t) lo = mid + 1;
    else hi = mid;
  }
  if (lo > 0 && Math.abs(points[lo - 1].at - t) <= Math.abs(points[lo].at - t)) return lo - 1;
  return lo;
}

interface TrendChartProps {
  points: HistoryPoint[];
  unit: ChartUnit;
  /** Shown under the chart when the series is not in the display currency. */
  note?: string;
  emptyText?: string;
}

/**
 * The balance line. The SVG viewBox matches the measured width so labels stay
 * crisp, the readout follows the pointer and the arrow keys, and the same
 * numbers are available to screen readers as a table.
 */
export function TrendChart({ points, unit, note, emptyText }: TrendChartProps) {
  const boxRef = useRef<HTMLDivElement>(null);
  const svgRef = useRef<SVGSVGElement>(null);
  const tipRef = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  const [active, setActive] = useState<number | null>(null);
  const [tipSize, setTipSize] = useState({ w: 0, h: 0 });

  const series = useMemo<ChartPoint[]>(() => {
    const out: ChartPoint[] = [];
    for (const p of points) {
      if (!p.ok) continue;
      const v = unit === 'CNY' ? p.remaining_cny : p.remaining_usd;
      if (v === null || v === undefined) continue;
      out.push({ at: p.at, value: v });
    }
    return out;
  }, [points, unit]);

  useEffect(() => {
    const el = boxRef.current;
    if (!el) return;
    const update = () => setWidth(el.clientWidth);
    update();
    const observer = new ResizeObserver(update);
    observer.observe(el);
    return () => observer.disconnect();
  }, []);

  // A new series invalidates the readout.
  useEffect(() => {
    setActive(null);
  }, [series]);

  useLayoutEffect(() => {
    const el = tipRef.current;
    if (!el || active === null) return;
    setTipSize({ w: el.offsetWidth, h: el.offsetHeight });
  }, [active, series]);

  const sampled = useMemo(() => {
    if (series.length <= 30) return series;
    const step = Math.ceil(series.length / 30);
    const out: ChartPoint[] = [];
    for (let i = 0; i < series.length; i += step) out.push(series[i]);
    const last = series[series.length - 1];
    if (out[out.length - 1].at !== last.at) out.push(last);
    return out;
  }, [series]);

  if (series.length < 2) {
    return (
      <div className="chart-wrap">
        <div className="chart-empty" role="status">
          {emptyText ?? '还没有足够的数据，账号抓取成功后这里会出现曲线'}
        </div>
      </div>
    );
  }

  const W = Math.max(width, 240);
  const t0 = series[0].at;
  const t1 = series[series.length - 1].at;
  const spanT = Math.max(t1 - t0, 1);
  let minV = Infinity;
  let maxV = -Infinity;
  for (const p of series) {
    if (p.value < minV) minV = p.value;
    if (p.value > maxV) maxV = p.value;
  }
  const rawSpan = maxV - minV;
  if (rawSpan < 1e-9) {
    minV -= 1;
    maxV += 1;
  }
  const pad = (maxV - minV) * 0.08;
  const lowest = minV;
  minV -= pad;
  maxV += pad;
  if (minV < 0 && lowest >= 0) minV = 0;
  const spanV = Math.max(maxV - minV, 1e-9);

  const x = (t: number) => PAD.left + ((t - t0) / spanT) * (W - PAD.left - PAD.right);
  const y = (v: number) => PAD.top + (1 - (v - minV) / spanV) * (HEIGHT - PAD.top - PAD.bottom);

  const line = series
    .map((p, i) => `${i === 0 ? 'M' : 'L'}${x(p.at).toFixed(1)} ${y(p.value).toFixed(1)}`)
    .join('');
  const area = `${line}L${x(t1).toFixed(1)} ${HEIGHT - PAD.bottom}L${x(t0).toFixed(1)} ${HEIGHT - PAD.bottom}Z`;
  const last = series[series.length - 1];

  const withTime = spanT < 3 * 86400;
  const xLabel = (t: number) => {
    const d = new Date(t * 1000);
    const two = (n: number) => String(n).padStart(2, '0');
    const day = `${two(d.getMonth() + 1)}-${two(d.getDate())}`;
    return withTime ? `${day} ${two(d.getHours())}:${two(d.getMinutes())}` : day;
  };

  const activePoint = active === null ? null : series[active];
  const readout = activePoint
    ? `${fmtTime(activePoint.at)}，${formatValue(activePoint.value, unit)}`
    : `共 ${series.length} 个数据点，最新 ${formatValue(last.value, unit)}，按左右方向键逐点查看`;

  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const step = event.shiftKey ? 20 : 1;
    let next: number | null = null;
    switch (event.key) {
      case 'ArrowLeft':
      case 'ArrowDown':
        next = Math.max(0, (active ?? series.length - 1) - step);
        break;
      case 'ArrowRight':
      case 'ArrowUp':
        next = Math.min(series.length - 1, (active ?? -1) + step);
        break;
      case 'PageUp':
        next = Math.max(0, (active ?? series.length - 1) - 20);
        break;
      case 'PageDown':
        next = Math.min(series.length - 1, (active ?? -1) + 20);
        break;
      case 'Home':
        next = 0;
        break;
      case 'End':
        next = series.length - 1;
        break;
      case 'Escape':
        setActive(null);
        return;
      default:
        return;
    }
    event.preventDefault();
    setActive(next);
  };

  const onPointerMove = (clientX: number) => {
    const rect = svgRef.current?.getBoundingClientRect();
    if (!rect || rect.width === 0) return;
    const px = ((clientX - rect.left) / rect.width) * W;
    const t = t0 + ((px - PAD.left) / (W - PAD.left - PAD.right)) * spanT;
    setActive(nearestIndex(series, t));
  };

  // Keep the readout inside the chart box: clamp horizontally and flip it
  // below the point when there is no room above.
  let tipLeft = 0;
  let tipTop = 0;
  if (activePoint) {
    const px = x(activePoint.at);
    const py = y(activePoint.value);
    const w = tipSize.w || 220;
    const h = tipSize.h || 48;
    tipLeft = Math.min(Math.max(px - w / 2, 8), Math.max(8, W - w - 8));
    tipTop = py - h - 10;
    if (tipTop < 4) tipTop = Math.min(py + 12, HEIGHT - h - 4);
  }

  return (
    <div className="chart-wrap">
      <div
        className="chart-box"
        ref={boxRef}
        tabIndex={0}
        role="group"
        aria-label={`余额趋势图，${readout}`}
        onKeyDown={onKeyDown}
        onBlur={(event) => {
          if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setActive(null);
        }}
      >
        <svg
          ref={svgRef}
          className="chart"
          viewBox={`0 0 ${W} ${HEIGHT}`}
          aria-hidden="true"
          onPointerMove={(event) => onPointerMove(event.clientX)}
          onPointerLeave={() => setActive(null)}
        >
          {[0, 1, 2, 3].map((i) => {
            const gv = minV + (spanV * i) / 3;
            const gy = y(gv);
            return (
              <g key={i}>
                <line className="chart-grid" x1={PAD.left} x2={W - PAD.right} y1={gy} y2={gy} />
                <text className="chart-label" x={PAD.left - 8} y={gy + 4} textAnchor="end">
                  {formatAxis(gv, unit, spanV)}
                </text>
              </g>
            );
          })}
          {[0, 0.5, 1].map((f) => {
            const t = t0 + spanT * f;
            const anchor = f === 0 ? 'start' : f === 1 ? 'end' : 'middle';
            return (
              <text key={f} className="chart-label" x={x(t)} y={HEIGHT - 8} textAnchor={anchor}>
                {xLabel(t)}
              </text>
            );
          })}
          <path className="chart-area" d={area} />
          <path className="chart-line" d={line} />
          {activePoint ? (
            <>
              <line
                className="chart-cursor"
                x1={x(activePoint.at)}
                x2={x(activePoint.at)}
                y1={PAD.top}
                y2={HEIGHT - PAD.bottom}
              />
              <circle className="chart-dot" cx={x(activePoint.at)} cy={y(activePoint.value)} r={4} />
            </>
          ) : (
            <circle className="chart-dot" cx={x(last.at)} cy={y(last.value)} r={3.5} />
          )}
          <rect
            className="chart-hit"
            x={PAD.left}
            y={PAD.top}
            width={Math.max(0, W - PAD.left - PAD.right)}
            height={HEIGHT - PAD.top - PAD.bottom}
          />
        </svg>
        {activePoint ? (
          <div className="chart-tip" ref={tipRef} style={{ left: tipLeft, top: tipTop }}>
            <div className="chart-tip-time">{fmtTime(activePoint.at)}</div>
            <div className="chart-tip-value">{formatValue(activePoint.value, unit)}</div>
          </div>
        ) : null}
        <div className="sr-only" aria-live="polite">
          {activePoint ? readout : ''}
        </div>
      </div>
      {note ? <p className="field-hint" style={{ marginTop: 8 }}>{note}</p> : null}
      <table className="sr-only">
        <caption>
          余额趋势数据，共 {series.length} 个数据点
          {sampled.length < series.length ? `，抽样显示 ${sampled.length} 个` : ''}
        </caption>
        <thead>
          <tr>
            <th scope="col">时间</th>
            <th scope="col">数值</th>
          </tr>
        </thead>
        <tbody>
          {sampled.map((p) => (
            <tr key={p.at}>
              <td>{fmtTime(p.at)}</td>
              <td>{formatValue(p.value, unit)}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
