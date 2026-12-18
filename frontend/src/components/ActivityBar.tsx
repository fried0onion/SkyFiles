import { Activity, ArrowDown, ArrowUp, CheckCircle2, ChevronUp, ShieldCheck } from 'lucide-react';
import type { TransferRecord } from '../api';
import { cx } from '../lib/cx';
import { formatSpeed } from '../lib/format';
import { useApp } from '../state/store';

const ACTIVE_ORDER: Record<string, number> = {
  running: 0,
  verifying: 1,
  queued: 2,
  paused: 3,
};

function isActive(t: TransferRecord): boolean {
  return t.status in ACTIVE_ORDER;
}

function progressPct(t: TransferRecord): number {
  if (t.totalBytes <= 0) return t.status === 'verifying' || t.status === 'completed' ? 100 : 0;
  return Math.min(100, Math.max(0, (t.transferredBytes / t.totalBytes) * 100));
}

export function ActivityBar() {
  const { transfers, transferSummary, inspectorOpen, inspectorTab, openTransfersPanel, setInspectorOpen } = useApp();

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

  const panelOpen = inspectorOpen && inspectorTab === 'transfers';

  // The bar is a toggle: clicking it opens the Transfers pane, and clicking
  // again (while that pane is showing) closes the inspector. Previously it
  // called openTransfersPanel unconditionally, so the pane could never be
  // collapsed from the bar.
  const handleClick = (): void => {
    if (panelOpen) {
      setInspectorOpen(false);
    } else {
      openTransfersPanel();
    }
  };

  return (
    <button
      type="button"
      className={cx(
        'activity-bar',
        activeCount > 0 && 'is-busy',
        panelOpen && 'is-open',
      )}
      onClick={handleClick}
      aria-label={panelOpen ? `${statusLabel}. Close Transfers panel.` : `${statusLabel}. Open Transfers panel.`}
      aria-expanded={panelOpen}
      title={panelOpen ? 'Close Transfers panel' : 'Open Transfers panel'}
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

      <span className="activity-lines" aria-hidden="true">
        {active.length > 0 ? (
          active.slice(0, 2).map((t) => {
            const pct = progressPct(t);
            return (
              <span
                className={cx('activity-line', `is-${t.kind}`)}
                key={t.id}
                title={`${t.kind === 'upload' ? 'Uploading' : 'Downloading'} ${t.name} · ${Math.round(pct)}%`}
              >
                <span className={cx('activity-line-dir', `is-${t.kind}`)}>
                  {t.kind === 'upload' ? (
                    <ArrowUp size={10} strokeWidth={2.6} />
                  ) : (
                    <ArrowDown size={10} strokeWidth={2.6} />
                  )}
                </span>
                <span className="activity-line-name">{t.name}</span>
                <span
                  className={cx(
                    'activity-line-bar',
                    `is-${t.kind}`,
                    t.status === 'paused' && 'is-paused',
                    t.status === 'verifying' && 'is-verifying',
                  )}
                >
                  <span style={{ width: `${pct}%` }} />
                </span>
              </span>
            );
          })
        ) : (
          <span className="activity-idle-note">
            <ShieldCheck size={12.5} strokeWidth={2} />
            <span>Transfers stay in-app · verified end to end</span>
          </span>
        )}
      </span>

      <span className="activity-right">
        <span className="activity-speed" aria-label={`Transfer bandwidth: up ${formatSpeed(uploadSpeed)}, down ${formatSpeed(downloadSpeed)}`}>
          <span className="activity-speed-item is-upload" title="Upload bandwidth">
            <ArrowUp size={11.5} strokeWidth={2.6} aria-hidden="true" />
            <span className="activity-speed-value">{formatSpeed(uploadSpeed)}</span>
          </span>
          <span className="activity-speed-item is-download" title="Download bandwidth">
            <ArrowDown size={11.5} strokeWidth={2.6} aria-hidden="true" />
            <span className="activity-speed-value">{formatSpeed(downloadSpeed)}</span>
          </span>
        </span>
        <span
          className={cx('activity-badge', activeCount > 0 ? 'is-active' : failedCount > 0 ? 'is-warn' : 'is-idle')}
          title={`${activeCount} active ${activeCount === 1 ? 'transfer' : 'transfers'}`}
          aria-label={`${activeCount} active`}
        >
          {activeCount > 0 ? activeCount : failedCount > 0 ? '!' : <CheckCircle2 size={11} strokeWidth={2.6} />}
        </span>
        <span className={cx('activity-chev', panelOpen && 'is-open')} aria-hidden="true">
          <ChevronUp size={15} strokeWidth={2.1} />
        </span>
      </span>
    </button>
  );
}
