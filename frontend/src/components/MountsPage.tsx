import {
  Copy,
  Globe,
  HardDrive,
  HardDriveDownload,
  Info,
  Pencil,
  Plus,
  Trash2,
  Unplug,
} from 'lucide-react';
import type { MountConfig, MountRecord } from '../api';
import { cx } from '../lib/cx';
import { pluralize } from '../lib/format';
import { useApp } from '../state/store';
import { EmptyState } from './EmptyState';
import { ProviderGlyph } from './ProviderGlyph';

interface MountEntry {
  key: string;
  scope: string;
  scopeName: string;
  live?: MountRecord;
  config?: MountConfig;
}

function MountRow({ entry }: { entry: MountEntry }) {
  const { accounts, providers, navigate, copyText, openModal } = useApp();
  const { live, config } = entry;
  const isAll = entry.scope === 'all';
  const account = accounts.find((a) => a.id === entry.scope) ?? null;
  const spec = providers.find((p) => p.id === account?.provider);
  const mode = live?.mode ?? config?.mode ?? 'fuse';
  const isFuse = mode === 'fuse';
  const location = live?.location ?? config?.target ?? '';
  const stackAccounts = isAll ? accounts.slice(0, 3) : [];

  const goToFiles = () => {
    if (isAll) navigate({ view: 'files', accountId: null, path: '/' });
    else navigate({ view: 'files', accountId: entry.scope, path: '/' });
  };
  const stop = (e: React.MouseEvent) => e.stopPropagation();

  return (
    <article
      className={cx('mount-row', !live && 'is-unmounted')}
      onClick={goToFiles}
      title="Open files in this mount"
      role="button"
      tabIndex={0}
      onKeyDown={(e) => {
        if (e.key === 'Enter') goToFiles();
      }}
    >
      <div className={cx('mount-icon', isAll && 'mount-icon--stack')} aria-hidden="true">
        {isAll ? (
          stackAccounts.length > 0 ? (
            stackAccounts.map((acc, i) => (
              <span key={acc.id} className="mount-icon-tile" style={{ zIndex: 3 - i }}>
                <ProviderGlyph provider={acc.provider} size={18} />
              </span>
            ))
          ) : (
            <span className="mount-icon-tile">
              <HardDrive size={19} />
            </span>
          )
        ) : (
          <span className="mount-icon-tile">
            <ProviderGlyph provider={account?.provider ?? 'local'} size={20} />
          </span>
        )}
      </div>

      <div className="mount-row-main">
        <div className="mount-row-head">
          <h3 title={entry.scopeName}>{entry.scopeName}</h3>
          <span className={cx('mode-chip', isFuse ? 'mode-chip--fuse' : 'mode-chip--webdav')}>
            {isFuse ? <HardDrive size={12.5} /> : <Globe size={12.5} />}
            {isFuse ? 'FUSE' : 'WebDAV'}
          </span>
        </div>
        <p className="mount-row-sub">
          {isAll
            ? `All clouds · ${pluralize(accounts.length, 'account')} in one drive`
            : `${spec?.name ?? account?.name ?? 'Cloud'} · one account`}
        </p>
        <div className="mount-row-location">
          <code title={location || undefined}>
            {location || (isFuse ? 'Mount path set in its configuration' : 'WebDAV URL created on mount')}
          </code>
          {location ? (
            <button
              type="button"
              className="icon-btn icon-btn--xs"
              onClick={(e) => {
                stop(e);
                void copyText(location, isFuse ? 'Mount path' : 'WebDAV URL');
              }}
              title={isFuse ? 'Copy mount path' : 'Copy WebDAV URL'}
              aria-label={isFuse ? 'Copy mount path' : 'Copy WebDAV URL'}
            >
              <Copy size={13.5} />
            </button>
          ) : null}
        </div>
      </div>

      <div className="mount-row-actions" onClick={stop}>
        <button
          type="button"
          className="btn btn-secondary btn-sm"
          disabled={Boolean(live)}
          title={live ? 'Already mounted' : 'Mount this drive (asks for confirmation)'}
          onClick={() => config && openModal({ type: 'mountConfirm', config })}
        >
          <HardDriveDownload size={14.5} /> Mount
        </button>
        <button
          type="button"
          className="btn btn-ghost btn-sm"
          disabled={!live}
          title={live ? 'Unmount (configuration is kept)' : 'Not mounted'}
          onClick={() => live && openModal({ type: 'unmountMount', mount: live })}
        >
          <Unplug size={14.5} /> Unmount
        </button>
        <button
          type="button"
          className="btn btn-ghost btn-sm"
          disabled={Boolean(live) || !config}
          title={
            live
              ? 'Unmount first to edit this mount'
              : !config
                ? 'No saved configuration to edit'
                : 'Edit mode / location'
          }
          onClick={() => config && openModal({ type: 'mount', configId: config.id, scope: config.scope })}
        >
          <Pencil size={14.5} /> Edit
        </button>
        <button
          type="button"
          className="btn btn-ghost btn-sm"
          title="Mount details"
          onClick={() => openModal({ type: 'mountInfo', mount: live, config })}
        >
          <Info size={14.5} /> Info
        </button>
        <button
          type="button"
          className="btn btn-ghost btn-sm btn-danger-ghost"
          disabled={Boolean(live) || !config}
          title={
            live
              ? 'Unmount first, then delete the mount configuration'
              : !config
                ? 'No saved configuration to delete'
                : 'Delete the saved mount configuration from this computer'
          }
          onClick={() => config && openModal({ type: 'deleteMountConfig', config })}
        >
          <Trash2 size={14.5} /> Delete
        </button>
      </div>
    </article>
  );
}

export function MountsPage() {
  const { mounts, mountConfigs, openModal } = useApp();

  // Every mount setup: saved configurations joined with their live mounts
  // (plus any live mount that predates saved configurations).
  const byKey = new Map<string, MountEntry>();
  for (const cfg of mountConfigs) {
    // One mount per cloud — a legacy combined "All clouds" setup is not shown.
    if (cfg.scope === 'all') continue;
    byKey.set(cfg.id, { key: cfg.id, scope: cfg.scope, scopeName: cfg.scopeName, config: cfg });
  }
  for (const m of mounts) {
    if (m.scope === 'all') continue;
    const existing =
      (m.configId ? byKey.get(m.configId) : undefined) ??
      Array.from(byKey.values()).find((e) => e.scope === m.scope);
    if (existing) {
      existing.live = m;
    } else {
      byKey.set(m.id, { key: m.id, scope: m.scope, scopeName: m.scopeName, live: m });
    }
  }
  const entries = Array.from(byKey.values()).sort((a, b) => {
    if (Boolean(a.live) !== Boolean(b.live)) return a.live ? -1 : 1;
    return a.scopeName.localeCompare(b.scopeName);
  });
  const liveCount = entries.filter((e) => e.live).length;

  const goNewMount = () => {
    openModal({ type: 'mount' });
  };

  return (
    <div className="page-scroll">
      <div className="page-head">
        <div>
          <h1 className="page-title">Mounts</h1>
          <p className="page-sub">
            {entries.length > 0
              ? `${pluralize(liveCount, 'mount')} live · ${pluralize(entries.length, 'saved setup')}`
              : 'Clouds exposed as local drives and WebDAV shares'}
          </p>
        </div>
        <div className="page-head-actions">
          <button type="button" className="btn btn-primary" onClick={goNewMount}>
            <Plus size={16} /> New mount
          </button>
        </div>
      </div>

      {entries.length === 0 ? (
        <div className="panel panel--empty">
          <EmptyState
            art="mounts"
            title="No mounts yet"
          >
            <button type="button" className="btn btn-primary" onClick={() => openModal({ type: 'mount', scope: 'all' })}>
              <HardDriveDownload size={15.5} /> Mount all clouds
            </button>
            <button type="button" className="btn btn-secondary" onClick={goNewMount}>
              <Plus size={15} /> Choose a scope
            </button>
          </EmptyState>
        </div>
      ) : (
        <div className="mount-list">
          {entries.map((entry) => (
            <MountRow key={entry.key} entry={entry} />
          ))}
        </div>
      )}

    </div>
  );
}
