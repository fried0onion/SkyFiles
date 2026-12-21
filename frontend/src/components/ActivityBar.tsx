import { useEffect, useState } from 'react';
import { Activity, ArrowDown, ArrowUp, PanelRight, X } from 'lucide-react';
import type { TransferRecord } from '../api';
import { cx } from '../lib/cx';
import { formatSpeed } from '../lib/format';
import { useApp } from '../state/store';
import { SpeedChart } from './SpeedChart';

const ACTIVE_ORDER: Record<string, number> = {
  running: 0,
  verifying: 1,
  queued: 2,
  paused: 3,
};

function isActive(t: TransferRecord): boolean {
  return t.status in ACTIVE_ORDER;
}

export function ActivityBar() {
  const { transfers, transferSummary, loc, navigate, inspectorOpen, toggleInspector } = useApp();
  const [chartOpen, setChartOpen] = useState(false);

  useEffect(() => {
    if (!chartOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setChartOpen(false);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [chartOpen]);

  const active = transfers
    .filter(isActive)
    .sort((a, b) => ACTIVE_ORDER[a.status] - ACTIVE_ORDER[b.status] || (b.updatedAt || '').localeCompare(a.updatedAt || ''));

  const activeCount = transferSummary?.activeCount ?? active.length;
  const historyCount = transferSummary?.historyCount ?? transfers.length - active.length;
  const completedCount = transferSummary?.completedCount ?? 0;
  const failedCount = transferSummary?.failedCount ?? 0;
  const uploadSpeed = transferSummary?.uploadBytesPerSecond ?? 0;
  const downloadSpeed = transferSummary?.downloadBytesPerSecond ?? 0;
  const totalCount = transfers.length;

  let statusLabel: string;
  if (activeCount > 0) {
    statusLabel = `${totalCount} ${totalCount === 1 ? 'transfer' : 'transfers'} · ${activeCount} active`;
  } else if (failedCount > 0) {
    statusLabel = `${failedCount} failed · ${completedCount} verified`;
  } else if (historyCount > 0) {
    statusLabel = 'All transfers complete';
  } else {
    statusLabel = 'Idle · transfers verified';
  }

  const onTransfersPage = loc.view === 'transfers';
  const goToTransfers = (): void => {
    setChartOpen(false);
    navigate({ view: 'transfers', accountId: null, path: '/' });
  };

  return (
    <div className={cx('activity-bar', activeCount > 0 && 'is-busy', onTransfersPage && 'is-open')}>
      <button
        type="button"
        className="activity-main"
        onClick={goToTransfers}
        aria-label={`${statusLabel}. Open Transfers page.`}
        title="Open Transfers page"
      >
        <span className="activity-summary">
          <span
            className={cx(
              'activity-glyph',
              activeCount > 0 ? 'is-live' : failedCount > 0 ? 'is-warn' : 'is-idle',
            )}
            aria-hidden="true"
          >
            <Activity size={14.5} strokeWidth={2.1} />
          </span>
          <span className="activity-summary-text">{statusLabel}</span>
        </span>

      </button>

      <span className="activity-right">
        <button
          type="button"
          className="activity-speeds-btn"
          aria-expanded={chartOpen}
          aria-label={`Transfer bandwidth: up ${formatSpeed(uploadSpeed)}, down ${formatSpeed(downloadSpeed)}. Show bandwidth history.`}
          title="Bandwidth history"
          onClick={() => setChartOpen((v) => !v)}
        >
          <span className="activity-speed" aria-hidden="true">
            <span className="activity-speed-item is-upload" title="Upload bandwidth">
              <ArrowUp size={11.5} strokeWidth={2.6} aria-hidden="true" />
              <span className="activity-speed-value">{formatSpeed(uploadSpeed)}</span>
            </span>
            <span className="activity-speed-item is-download" title="Download bandwidth">
              <ArrowDown size={11.5} strokeWidth={2.6} aria-hidden="true" />
              <span className="activity-speed-value">{formatSpeed(downloadSpeed)}</span>
            </span>
          </span>
        </button>
        <button
          type="button"
          className={cx('icon-btn icon-btn--toggle activity-inspector-btn', inspectorOpen && 'is-on')}
          onClick={toggleInspector}
          aria-pressed={inspectorOpen}
          title={inspectorOpen ? 'Hide inspector' : 'Show inspector'}
          aria-label="Toggle inspector"
        >
          <PanelRight size={16} />
        </button>
      </span>

      {chartOpen ? (
        <>
          <div
            className="activity-chart-backdrop"
            onMouseDown={() => setChartOpen(false)}
            onContextMenu={(e) => {
              e.preventDefault();
              setChartOpen(false);
            }}
          />
          <div className="activity-chart-card" role="dialog" aria-label="Bandwidth history">
            <div className="activity-chart-head">
              <span>Bandwidth</span>
              <button
                type="button"
                className="icon-btn icon-btn--xs"
                aria-label="Close bandwidth history"
                title="Close"
                onClick={() => setChartOpen(false)}
              >
                <X size={13} />
              </button>
            </div>
            <SpeedChart />
          </div>
        </>
      ) : null}
    </div>
  );
}
