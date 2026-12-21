import { useEffect, useRef, useState } from 'react';
import { ArrowDown, ArrowUp } from 'lucide-react';
import { formatSpeed } from '../lib/format';
import { useApp } from '../state/store';

interface Pt {
  up: number;
  down: number;
}

const MAX_SAMPLES = 60;
const MB = 1024 * 1024;

/** Live up/down bandwidth chart, sampled once per second from the
 *  transfer summary. Used in the transfers panel and the activity-bar card. */
export function SpeedChart({ compact = false }: { compact?: boolean }) {
  const { transferSummary } = useApp();
  const speedsRef = useRef({ up: 0, down: 0 });
  const [samples, setSamples] = useState<Pt[]>(() => {
    const up = transferSummary?.uploadBytesPerSecond ?? 0;
    const down = transferSummary?.downloadBytesPerSecond ?? 0;
    return Array.from({ length: 12 }, () => ({ up, down }));
  });

  useEffect(() => {
    speedsRef.current = {
      up: transferSummary?.uploadBytesPerSecond ?? 0,
      down: transferSummary?.downloadBytesPerSecond ?? 0,
    };
  }, [transferSummary?.uploadBytesPerSecond, transferSummary?.downloadBytesPerSecond]);

  useEffect(() => {
    const id = window.setInterval(() => {
      setSamples((prev) => [...prev.slice(-(MAX_SAMPLES - 1)), { ...speedsRef.current }]);
    }, 1000);
    return () => window.clearInterval(id);
  }, []);

  const upNow = transferSummary?.uploadBytesPerSecond ?? 0;
  const downNow = transferSummary?.downloadBytesPerSecond ?? 0;
  const max = Math.max(MB, ...samples.flatMap((s) => [s.up, s.down]));

  const W = 280;
  const H = compact ? 52 : 84;
  const PAD = 3;
  const span = Math.max(1, samples.length - 1);
  const line = (pick: (p: Pt) => number) =>
    samples
      .map((s, i) => {
        const x = PAD + (i / span) * (W - PAD * 2);
        const y = H - PAD - (pick(s) / max) * (H - PAD * 2);
        return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`;
      })
      .join(' ');
  const area = (pick: (p: Pt) => number) =>
    `${line(pick)} L${(PAD + ((samples.length - 1) / span) * (W - PAD * 2)).toFixed(1)},${H - PAD} L${PAD},${H - PAD} Z`;

  return (
    <div className={`speed-chart${compact ? ' speed-chart--compact' : ''}`}>
      <div className="speed-chart-legend" aria-hidden="true">
        <span className="speed-chart-legend-item is-upload">
          <ArrowUp size={11} strokeWidth={2.6} /> {formatSpeed(upNow)}
        </span>
        <span className="speed-chart-legend-item is-download">
          <ArrowDown size={11} strokeWidth={2.6} /> {formatSpeed(downNow)}
        </span>
      </div>
      <svg
        className="speed-chart-svg"
        viewBox={`0 0 ${W} ${H}`}
        preserveAspectRatio="none"
        role="img"
        aria-label={`Bandwidth: up ${formatSpeed(upNow)}, down ${formatSpeed(downNow)}`}
      >
        <path d={area((s) => s.up)} style={{ fill: 'var(--accent)', opacity: 0.16 }} stroke="none" />
        <path d={area((s) => s.down)} style={{ fill: 'var(--activity-down)', opacity: 0.16 }} stroke="none" />
        <path d={line((s) => s.up)} style={{ stroke: 'var(--accent)' }} fill="none" strokeWidth={1.6} strokeLinejoin="round" />
        <path d={line((s) => s.down)} style={{ stroke: 'var(--activity-down)' }} fill="none" strokeWidth={1.6} strokeLinejoin="round" />
      </svg>
    </div>
  );
}
