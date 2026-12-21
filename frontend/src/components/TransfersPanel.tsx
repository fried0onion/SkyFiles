import { useMemo, useState } from 'react';
import {
  AlertTriangle,
  ArrowDown,
  ArrowUp,
  ArrowUpDown,
  Check,
  CheckCircle2,
  ChevronDown,
  History,
  Loader2,
  Pause,
  Play,
  RotateCcw,
  ShieldCheck,
  Square,
  Trash2,
  X,
  XCircle,
} from 'lucide-react';
import type { TransferRecord, TransferSummary } from '../api';
import { cx } from '../lib/cx';
import { formatBytes, formatDateTime, formatEta, formatSpeed, relativeTime } from '../lib/format';
import { useApp } from '../state/store';
import { ProviderGlyph } from './ProviderGlyph';
import { SpeedChart } from './SpeedChart';

const ACTIVE_ORDER: Record<string, number> = {
  running: 0,
  verifying: 1,
  queued: 2,
  paused: 3,
};

type HistoryFilter = 'all' | 'upload' | 'download' | 'completed' | 'failed';

const FILTERS: { value: HistoryFilter; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'upload', label: 'Uploads' },
  { value: 'download', label: 'Downloads' },
  { value: 'completed', label: 'Completed' },
  { value: 'failed', label: 'Failed' },
];

const ZERO_SUMMARY: TransferSummary = {
  activeCount: 0,
  activeUploads: 0,
  activeDownloads: 0,
  uploadBytesPerSecond: 0,
  downloadBytesPerSecond: 0,
  totalBytesPerSecond: 0,
  pendingBytes: 0,
  historyCount: 0,
  completedCount: 0,
  failedCount: 0,
};

function isActive(t: TransferRecord): boolean {
  return t.status in ACTIVE_ORDER;
}

function progressPct(t: TransferRecord): number {
  if (t.totalBytes <= 0) return t.status === 'completed' || t.status === 'verifying' ? 100 : 0;
  return Math.min(100, Math.max(0, (t.transferredBytes / t.totalBytes) * 100));
}

function etaLabel(t: TransferRecord): string {
  if (t.status === 'paused') return 'Paused';
  if (t.status === 'queued') return 'Queued';
  if (t.status === 'verifying') return 'Verifying…';
  if (t.status === 'completed') return 'Done';
  if (t.status === 'failed') return 'Failed';
  if (t.status === 'canceled') return 'Canceled';
  if (t.bytesPerSecond <= 0) return '—';
  const remaining = Math.max(0, t.totalBytes - t.transferredBytes);
  return formatEta(remaining / t.bytesPerSecond);
}

function subtitleFor(t: TransferRecord): string {
  const cloud = t.accountName ?? 'Local';
  return `${cloud} · ${t.remotePath ?? t.localPath ?? t.name}`;
}

function matchesFilter(t: TransferRecord, filter: HistoryFilter): boolean {
  switch (filter) {
    case 'upload':
      return t.kind === 'upload';
    case 'download':
      return t.kind === 'download';
    case 'completed':
      return t.status === 'completed';
    case 'failed':
      return t.status === 'failed' || t.status === 'canceled';
    default:
      return true;
  }
}

function DetailRows({ t }: { t: TransferRecord }) {
  const finished = t.finishedAt ?? (t.status === 'completed' || t.status === 'failed' || t.status === 'canceled' ? t.updatedAt : undefined);
  return (
    <div className="transfer-details">
      {t.localPath ? (
        <div className="transfer-detail-row">
          <span>Local</span>
          <code title={t.localPath}>{t.localPath}</code>
        </div>
      ) : null}
      {t.remotePath ? (
        <div className="transfer-detail-row">
          <span>Remote</span>
          <code title={t.remotePath}>{t.remotePath}</code>
        </div>
      ) : null}
      <div className="transfer-detail-row">
        <span>Started</span>
        <span title={formatDateTime(t.startedAt)}>{formatDateTime(t.startedAt)}</span>
      </div>
      {finished ? (
        <div className="transfer-detail-row">
          <span>Finished</span>
          <span title={formatDateTime(finished)}>{formatDateTime(finished)}</span>
        </div>
      ) : null}
      {t.sha256 ? (
        <div className="transfer-detail-row">
          <span>SHA-256</span>
          <code title={t.sha256}>{t.sha256}</code>
        </div>
      ) : null}
      {t.error ? (
        <div className="transfer-detail-row transfer-detail-row--error">
          <span>Error</span>
          <span>{t.error}</span>
        </div>
      ) : null}
    </div>
  );
}

function TransferRow({
  t,
  provider,
  expanded,
  selected,
  checked,
  busy,
  onActivate,
  onToggleCheck,
  onPause,
  onResume,
  onCancel,
  onRetry,
}: {
  t: TransferRecord;
  provider?: string;
  expanded: boolean;
  selected: boolean;
  checked: boolean;
  busy: boolean;
  onActivate(t: TransferRecord): void;
  onToggleCheck(id: string): void;
  onPause(id: string): void;
  onResume(id: string): void;
  onCancel(id: string): void;
  onRetry(id: string, restart: boolean): void;
}) {
  const active = isActive(t);
  const pct = progressPct(t);
  const sub = subtitleFor(t);
  const timeIso = t.finishedAt ?? t.updatedAt;
  const statusClass = active ? 'is-active' : `is-${t.status}`;

  return (
    <div
      className={cx(
        'transfer-item',
        active ? 'transfer-item--active' : 'transfer-item--history',
        statusClass,
        expanded && 'is-expanded',
        selected && 'is-selected',
      )}
      data-transfer-id={t.id}
      data-transfer-status={t.status}
    >
      <button
        type="button"
        className="transfer-main"
        onClick={() => onActivate(t)}
        aria-expanded={expanded}
        title={sub}
      >
        {active ? (
          <span
            className={cx('transfer-check', checked && 'is-checked')}
            role="checkbox"
            aria-checked={checked}
            aria-label={`Select ${t.name} for bulk actions`}
            onClick={(e) => {
              e.stopPropagation();
              onToggleCheck(t.id);
            }}
          >
            {checked ? <Check size={11} strokeWidth={3.2} /> : null}
          </span>
        ) : null}
        {active ? (
          <span className={cx('transfer-dir-tile', `is-${t.kind}`)} aria-hidden="true">
            {t.kind === 'upload' ? (
              <ArrowUp size={15} strokeWidth={2.2} />
            ) : (
              <ArrowDown size={15} strokeWidth={2.2} />
            )}
          </span>
        ) : (
          <span className={cx('transfer-status-icon', `is-${t.status}`)} aria-hidden="true">
            {t.status === 'completed' ? (
              <CheckCircle2 size={16} strokeWidth={2.1} />
            ) : t.status === 'failed' ? (
              <AlertTriangle size={15.5} strokeWidth={2.1} />
            ) : (
              <XCircle size={15.5} strokeWidth={2.1} />
            )}
          </span>
        )}

        <span className="transfer-body">
          <span className="transfer-title-row">
            {!active ? (
              <span className={cx('transfer-dir-mini', `is-${t.kind}`)} aria-hidden="true">
                {t.kind === 'upload' ? (
                  <ArrowUp size={10.5} strokeWidth={2.6} />
                ) : (
                  <ArrowDown size={10.5} strokeWidth={2.6} />
                )}
              </span>
            ) : null}
            <span className="transfer-name" title={t.name}>
              {t.name}
            </span>
            {active ? (
              <span className="transfer-pct">{Math.round(pct)}%</span>
            ) : (
              <span className="transfer-time" title={formatDateTime(timeIso)}>
                {relativeTime(timeIso)}
              </span>
            )}
          </span>

          <span className="transfer-sub" title={sub}>
            {provider ? <ProviderGlyph provider={provider} size={11} /> : null}
            <span className="transfer-sub-text">{sub}</span>
          </span>

          {active ? (
            <>
              <span
                className={cx(
                  'transfer-progress',
                  `is-${t.kind}`,
                  t.status === 'paused' && 'is-paused',
                  t.status === 'verifying' && 'is-verifying',
                )}
                role="progressbar"
                aria-valuemin={0}
                aria-valuemax={100}
                aria-valuenow={Math.round(pct)}
                aria-label={`${t.name} ${Math.round(pct)}%`}
              >
                <span style={{ width: `${pct}%` }} />
              </span>
              <span className="transfer-meta-line">
                <span>
                  {formatBytes(t.transferredBytes)} <span className="transfer-of">of {formatBytes(t.totalBytes)}</span>
                </span>
                <span className="transfer-meta-dot">·</span>
                <span>{t.status === 'paused' ? 'Paused' : formatSpeed(t.bytesPerSecond)}</span>
                <span className="transfer-meta-dot">·</span>
                <span>ETA {etaLabel(t)}</span>
              </span>
              <span className="transfer-badges">
                {t.protocol ? <span className="transfer-chip">{t.protocol}</span> : null}
                {t.status === 'paused' ? (
                  <span className="transfer-chip transfer-chip--warn">Paused</span>
                ) : null}
                {t.status === 'verifying' ? (
                  <span className="transfer-chip transfer-chip--accent">Verifying</span>
                ) : null}
                {t.resumed ? <span className="transfer-chip transfer-chip--soft">Resumed</span> : null}
              </span>
            </>
          ) : (
            <>
              {t.status === 'completed' && (t.verified || t.verification || t.sha256) ? (
                <span className="transfer-verify">
                  <ShieldCheck size={11.5} strokeWidth={2.2} aria-hidden="true" />
                  <span className="transfer-verify-label">{t.verification ?? 'Verified'}</span>
                  {t.sha256 ? <code title={t.sha256}>{t.sha256.slice(0, 8)}</code> : null}
                </span>
              ) : null}
              {t.status === 'failed' || t.status === 'canceled' ? (
                <span className="transfer-error">
                  {t.error ?? (t.status === 'failed' ? 'Transfer failed' : 'Canceled')}
                </span>
              ) : null}
              <span className="transfer-meta-line">
                <span>{t.kind === 'upload' ? 'Upload' : 'Download'}</span>
                <span className="transfer-meta-dot">·</span>
                <span>{formatBytes(t.totalBytes)}</span>
                <span className="transfer-meta-dot">·</span>
                <span>{t.protocol ?? 'Direct'}</span>
                {t.resumed ? <span className="transfer-inline-badge">Resumed</span> : null}
              </span>
            </>
          )}
        </span>

        <span className={cx('transfer-chev', expanded && 'is-open')} aria-hidden="true">
          <ChevronDown size={14} />
        </span>
      </button>

      {active ? (
        <div className="transfer-row-actions">
          {t.status === 'paused' ? (
            <button type="button" className="btn btn-ghost btn-sm" disabled={busy} onClick={() => onResume(t.id)} title="Resume transfer">
              <Play size={12.5} /> Resume
            </button>
          ) : (
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              disabled={busy || t.status === 'verifying'}
              title={t.status === 'verifying' ? 'Verifying transfers can’t be paused' : 'Pause transfer'}
              onClick={() => onPause(t.id)}
            >
              <Pause size={12.5} /> Pause
            </button>
          )}
          <button
            type="button"
            className="btn btn-ghost btn-sm btn-danger-ghost"
            disabled={busy}
            title="Stop transfer"
            onClick={() => onCancel(t.id)}
          >
            <Square size={12} /> Stop
          </button>
        </div>
      ) : null}

      {!active && (t.status === 'failed' || t.status === 'canceled') ? (
        <div className="transfer-row-actions">
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            disabled={busy}
            title={t.resumable ? 'Resume from where it stopped' : 'Start again from the beginning'}
            onClick={() => onRetry(t.id, !t.resumable)}
          >
            {t.resumable ? <Play size={12.5} /> : <RotateCcw size={12.5} />}
            {t.resumable ? 'Resume' : 'Restart'}
          </button>
        </div>
      ) : null}

      {expanded ? <DetailRows t={t} /> : null}
    </div>
  );
}

export function TransfersPanel() {
  const {
    transfers,
    transferSummary,
    accounts,
    pool,
    selectFile,
    clearTransferHistory,
    pauseTransfer,
    resumeTransfer,
    cancelTransfer,
    retryTransfer,
  } = useApp();
  const [filter, setFilter] = useState<HistoryFilter>('all');
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [clearing, setClearing] = useState(false);
  const [checkedIds, setCheckedIds] = useState<Set<string>>(new Set());
  const [busyIds, setBusyIds] = useState<Set<string>>(new Set());

  const toggleCheck = (id: string): void => {
    setCheckedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const runBulk = async (ids: string[], fn: (id: string) => Promise<void>): Promise<void> => {
    if (ids.length === 0) return;
    setBusyIds((prev) => new Set([...prev, ...ids]));
    for (const id of ids) {
      await fn(id);
    }
    setBusyIds((prev) => {
      const next = new Set(prev);
      for (const id of ids) next.delete(id);
      return next;
    });
  };

  const checkedActive = transfers.filter((t) => isActive(t) && checkedIds.has(t.id));
  const bulkPause = (): void => void runBulk(checkedActive.filter((t) => t.status === 'running' || t.status === 'queued').map((t) => t.id), pauseTransfer);
  const bulkResume = (): void => void runBulk(checkedActive.filter((t) => t.status === 'paused').map((t) => t.id), resumeTransfer);
  const bulkStop = (): void => void runBulk(checkedActive.map((t) => t.id), cancelTransfer);


  const active = useMemo(
    () =>
      transfers
        .filter(isActive)
        .sort((a, b) => ACTIVE_ORDER[a.status] - ACTIVE_ORDER[b.status] || (b.updatedAt || '').localeCompare(a.updatedAt || '')),
    [transfers],
  );
  const history = useMemo(
    () =>
      transfers
        .filter((t) => !isActive(t))
        .sort((a, b) =>
          (b.finishedAt || b.updatedAt || '').localeCompare(a.finishedAt || a.updatedAt || ''),
        ),
    [transfers],
  );
  const filteredHistory = useMemo(
    () => history.filter((t) => matchesFilter(t, filter)),
    [history, filter],
  );

  const failedList = history.filter((t) => t.status === 'failed' || t.status === 'canceled');
  const [retryingAll, setRetryingAll] = useState(false);
  const retryAllFailed = async (): Promise<void> => {
    if (retryingAll || failedList.length === 0) return;
    setRetryingAll(true);
    for (const t of failedList) {
      await retryTransfer(t.id, !t.resumable);
    }
    setRetryingAll(false);
  };

  const fallbackSummary = useMemo<TransferSummary>(() => {
    if (transferSummary) return transferSummary;
    let upload = 0;
    let download = 0;
    for (const t of active) {
      if (t.status === 'running') {
        if (t.kind === 'upload') upload += t.bytesPerSecond;
        else download += t.bytesPerSecond;
      }
    }
    return {
      ...ZERO_SUMMARY,
      activeCount: active.length,
      activeUploads: active.filter((t) => t.kind === 'upload').length,
      activeDownloads: active.filter((t) => t.kind === 'download').length,
      uploadBytesPerSecond: upload,
      downloadBytesPerSecond: download,
      totalBytesPerSecond: upload + download,
      pendingBytes: active.reduce((sum, t) => sum + Math.max(0, t.totalBytes - t.transferredBytes), 0),
      historyCount: history.length,
      completedCount: history.filter((t) => t.status === 'completed').length,
      failedCount: history.filter((t) => t.status === 'failed').length,
    };
  }, [transferSummary, active, history]);

  const summary = transferSummary ?? fallbackSummary;

  const providerFor = (accountId?: string): string | undefined =>
    accountId ? accounts.find((a) => a.id === accountId)?.provider : undefined;

  const onActivate = (t: TransferRecord): void => {
    setSelectedId(t.id);
    if (t.accountId && t.remotePath) {
      const match = pool.find((f) => f.accountId === t.accountId && f.path === t.remotePath);
      if (match) {
        selectFile(match);
        setExpandedId(null);
        return;
      }
    }
    setExpandedId((prev) => (prev === t.id ? null : t.id));
  };

  const onClear = async (): Promise<void> => {
    if (clearing || history.length === 0) return;
    setClearing(true);
    try {
      await clearTransferHistory();
    } finally {
      setClearing(false);
    }
  };

  const summaryLine =
    summary.activeCount > 0
      ? `${summary.activeCount} active · ↑ ${formatSpeed(summary.uploadBytesPerSecond)} · ↓ ${formatSpeed(summary.downloadBytesPerSecond)}`
      : summary.historyCount > 0
        ? `No active transfers · ${summary.completedCount} completed`
        : 'No active transfers';

  return (
    <div className="transfers-panel" aria-label="Transfers">
      <div className="transfers-head">
        <div className="transfers-head-text">
          <h2>Transfers</h2>
          <p title={summaryLine}>{summaryLine}</p>
        </div>
        <button
          type="button"
          className="btn btn-secondary btn-sm transfers-clear"
          disabled={history.length === 0 || clearing}
          onClick={() => void onClear()}
          title={
            history.length === 0
              ? 'No transfer history to clear'
              : 'Clear completed, failed and canceled transfers — active transfers keep running'
          }
        >
          {clearing ? <Loader2 size={12.5} className="spin" /> : <Trash2 size={12.5} />}
          Clear history
        </button>
      </div>

      <div className="transfers-chart">
        <SpeedChart compact />
      </div>

      {checkedIds.size > 0 ? (
        <div className="transfers-bulk" role="toolbar" aria-label="Bulk transfer actions">
          <span>{checkedIds.size} selected</span>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            disabled={!checkedActive.some((t) => t.status === 'running' || t.status === 'queued')}
            onClick={bulkPause}
          >
            <Pause size={12.5} /> Pause
          </button>
          <button
            type="button"
            className="btn btn-ghost btn-sm"
            disabled={!checkedActive.some((t) => t.status === 'paused')}
            onClick={bulkResume}
          >
            <Play size={12.5} /> Resume
          </button>
          <button
            type="button"
            className="btn btn-ghost btn-sm btn-danger-ghost"
            disabled={checkedActive.length === 0}
            onClick={bulkStop}
          >
            <Square size={12} /> Stop
          </button>
          <button
            type="button"
            className="icon-btn icon-btn--xs"
            aria-label="Clear selection"
            title="Clear selection"
            onClick={() => setCheckedIds(new Set())}
          >
            <X size={13} />
          </button>
        </div>
      ) : null}

      {transfers.length === 0 ? (
        <div className="transfers-scroll">
          <div className="transfers-empty">
            <span className="transfers-empty-art" aria-hidden="true">
              <ArrowUpDown size={24} strokeWidth={1.8} />
            </span>
            <h3>No transfers yet</h3>
          </div>
        </div>
      ) : (
        <div className="transfers-scroll">
          <section className="transfers-section" aria-label="Active transfers">
            <div className="transfers-section-head">
              <h3>Active</h3>
              <span className={cx('transfers-count', active.length > 0 && 'is-live')}>{active.length}</span>
              {active.length > 0 ? (
                <span className="transfers-pending">{formatBytes(summary.pendingBytes)} pending</span>
              ) : null}
            </div>
            {active.length > 0 ? (
              <div className="transfers-list">
                {active.map((t) => (
                  <TransferRow
                    key={t.id}
                    t={t}
                    provider={providerFor(t.accountId)}
                    expanded={expandedId === t.id}
                    selected={selectedId === t.id}
                    checked={checkedIds.has(t.id)}
                    busy={busyIds.has(t.id)}
                    onToggleCheck={toggleCheck}
                    onPause={(id) => void runBulk([id], pauseTransfer)}
                    onResume={(id) => void runBulk([id], resumeTransfer)}
                    onCancel={(id) => void runBulk([id], cancelTransfer)}
                    onRetry={(id, restart) => void runBulk([id], (x) => retryTransfer(x, restart))}
                    onActivate={onActivate}
                  />
                ))}
              </div>
            ) : (
              <div className="transfers-inline-empty">
                <CheckCircle2 size={14} strokeWidth={2} />
                <span>Nothing in flight — you’re all caught up.</span>
              </div>
            )}
          </section>

          <section className="transfers-section" aria-label="Transfer history">
            <div className="transfers-section-head">
              <h3>History</h3>
              <span className="transfers-count">{history.length}</span>
              {history.length > 0 ? (
                <span className="transfers-pending">
                  {summary.completedCount} verified{summary.failedCount > 0 ? ` · ${summary.failedCount} failed` : ''}
                </span>
              ) : null}
              {failedList.length > 0 ? (
                <button
                  type="button"
                  className="btn btn-secondary btn-sm transfers-retry-all"
                  disabled={retryingAll}
                  title="Resume or restart every failed and canceled transfer"
                  onClick={() => void retryAllFailed()}
                >
                  <RotateCcw size={12.5} /> {retryingAll ? 'Retrying…' : `Retry all failed (${failedList.length})`}
                </button>
              ) : null}
            </div>

            {history.length > 0 ? (
              <>
                <div className="transfers-filters" role="group" aria-label="Filter transfer history">
                  {FILTERS.map((f) => (
                    <button
                      key={f.value}
                      type="button"
                      className={cx('transfer-filter', filter === f.value && 'is-active')}
                      aria-pressed={filter === f.value}
                      onClick={() => setFilter(f.value)}
                    >
                      {f.label}
                    </button>
                  ))}
                </div>
                {filteredHistory.length > 0 ? (
                  <div className="transfers-list">
                    {filteredHistory.map((t) => (
                      <TransferRow
                        key={t.id}
                        t={t}
                        provider={providerFor(t.accountId)}
                        expanded={expandedId === t.id}
                        selected={selectedId === t.id}
                        checked={checkedIds.has(t.id)}
                        busy={busyIds.has(t.id)}
                        onToggleCheck={toggleCheck}
                        onPause={(id) => void runBulk([id], pauseTransfer)}
                        onResume={(id) => void runBulk([id], resumeTransfer)}
                        onCancel={(id) => void runBulk([id], cancelTransfer)}
                        onRetry={(id, restart) => void runBulk([id], (x) => retryTransfer(x, restart))}
                        onActivate={onActivate}
                      />
                    ))}
                  </div>
                ) : (
                  <div className="transfers-inline-empty">
                    <History size={14} strokeWidth={2} />
                    <span>No {FILTERS.find((f) => f.value === filter)?.label.toLowerCase()} transfers in history.</span>
                  </div>
                )}
              </>
            ) : (
              <div className="transfers-inline-empty">
                <History size={14} strokeWidth={2} />
                <span>Completed and failed transfers will be archived here.</span>
              </div>
            )}
          </section>
        </div>
      )}
    </div>
  );
}
