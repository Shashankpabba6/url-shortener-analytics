import type { Count } from "./api";

/** Tiny dependency-free SVG bar chart for the daily click series. */
export function DailyChart({ data }: { data: Count[] }) {
  const w = 720, h = 180, pad = { l: 34, r: 8, t: 10, b: 24 };
  const max = Math.max(1, ...data.map((d) => d.count));
  const nice = Math.pow(10, Math.floor(Math.log10(max))) * Math.ceil(max / Math.pow(10, Math.floor(Math.log10(max))));
  const bw = (w - pad.l - pad.r) / Math.max(1, data.length);
  const y = (v: number) => pad.t + (h - pad.t - pad.b) * (1 - v / nice);
  return (
    <svg viewBox={`0 0 ${w} ${h}`} className="chart" role="img" aria-label="Clicks per day">
      {[0, 0.5, 1].map((f) => (
        <g key={f}>
          <line x1={pad.l} x2={w - pad.r} y1={y(nice * f)} y2={y(nice * f)} className="grid" />
          <text x={pad.l - 6} y={y(nice * f) + 4} textAnchor="end" className="axis">{Math.round(nice * f)}</text>
        </g>
      ))}
      {data.map((d, i) => (
        <g key={d.key}>
          <rect x={pad.l + i * bw + 1} y={y(d.count)} width={Math.max(1, bw - 2)} height={h - pad.b - y(d.count)} rx={2} className="bar">
            <title>{d.key}: {d.count} clicks</title>
          </rect>
          {(i === 0 || i === data.length - 1 || i % 7 === 0) && (
            <text x={pad.l + i * bw + bw / 2} y={h - 6} textAnchor="middle" className="axis">{d.key.slice(5)}</text>
          )}
        </g>
      ))}
    </svg>
  );
}

export function Breakdown({ title, rows }: { title: string; rows: Count[] }) {
  const total = rows.reduce((a, r) => a + r.count, 0) || 1;
  return (
    <div className="panel breakdown">
      <h3>{title}</h3>
      {rows.length === 0 && <p className="muted small">No data yet</p>}
      {rows.map((r) => (
        <div key={r.key} className="brow">
          <div className="bfill" style={{ width: `${(r.count / total) * 100}%` }} />
          <span>{r.key}</span><b>{r.count}</b>
        </div>
      ))}
    </div>
  );
}
