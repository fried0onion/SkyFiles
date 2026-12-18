import { useState } from 'react';
import {
  ArrowUpDown,
  Blend,
  Check,
  Clock3,
  Files,
  HardDrive,
  HardDriveDownload,
  Loader2,
  Monitor,
  Moon,
  Plus,
  Settings2,
  Star,
  Sun,
} from 'lucide-react';
import type { Skin, ThemeMode, ViewName } from '../api';
import { cx } from '../lib/cx';
import { formatBytes } from '../lib/format';
import { SKIN_LABEL } from '../lib/platform';
import { useApp } from '../state/store';
import { LogoMark } from './Logo';
import { ProviderGlyph } from './ProviderGlyph';

const NAV_ITEMS: { view: ViewName; label: string; icon: typeof Files }[] = [
  { view: 'files', label: 'All files', icon: Files },
  { view: 'favorites', label: 'Favorites', icon: Star },
  { view: 'recent', label: 'Recent', icon: Clock3 },
  { view: 'mounts', label: 'Mounts', icon: HardDrive },
];

const SKINS: Skin[] = ['macos', 'windows', 'linux'];
const THEMES: { value: ThemeMode; label: string; icon: typeof Sun }[] = [
  { value: 'system', label: 'Auto', icon: Monitor },
  { value: 'light', label: 'Light', icon: Sun },
  { value: 'dark', label: 'Dark', icon: Moon },
];

export function Sidebar() {
  const {
    loc,
    accounts,
    providers,
    mounts,
    stats,
    devTools,
    skin,
    themeMode,
    transparencyOn,
    inspectorOpen,
    inspectorTab,
    transferSummary,
    navigate,
    goToAccount,
    openModal,
    mountAll,
    openTransfersPanel,
    previewSkin,
    setTheme,
    toggleTransparency,
  } = useApp();
  const [mountingAll, setMountingAll] = useState(false);

  const allMounted = mounts.some((m) => m.scope === 'all');
  const providerName = (id: string): string => providers.find((p) => p.id === id)?.name ?? id;
  const providerColor = (id: string): string => providers.find((p) => p.id === id)?.color ?? '#0EA5E9';
  const mountedAccounts = new Set(mounts.filter((m) => m.scope !== 'all').map((m) => m.scope));

  const handleMountAll = async () => {
    if (mountingAll) return;
    setMountingAll(true);
    try {
      await mountAll();
    } finally {
      setMountingAll(false);
    }
  };

  const limit = stats?.cacheLimitBytes || 1;
  const total = stats?.totalBytes ?? 0;
  const seg = (bytes: number | undefined): string => `${Math.min(100, Math.max(0, ((bytes ?? 0) / limit) * 100))}%`;

  return (
    <aside className="sidebar" aria-label="Sidebar">
      <div className="brand-row">
        <LogoMark size={29} />
        <div className="brand-text">
          <span className="brand-name">SkyFiles</span>
          <span className="brand-tag">Every cloud, one sky.</span>
        </div>
      </div>

      <div className="sidebar-scroll">
        <nav className="nav-group" aria-label="Primary">
          {NAV_ITEMS.map((item) => {
            const active = loc.view === item.view;
            const Icon = item.icon;
            return (
              <button
                key={item.view}
                type="button"
                className={cx('nav-item', active && 'is-active')}
                aria-current={active ? 'page' : undefined}
                onClick={() => navigate({ view: item.view, accountId: null, path: '/' })}
              >
                <Icon size={16.5} strokeWidth={1.9} className="nav-icon" />
                <span className="nav-label">{item.label}</span>
                {item.view === 'mounts' && mounts.length > 0 ? (
                  <span className="nav-count">{mounts.length}</span>
                ) : null}
              </button>
            );
          })}
          <button
            type="button"
            className={cx(
              'nav-item',
              'nav-item--transfers',
              inspectorOpen && inspectorTab === 'transfers' && 'is-panel-open',
            )}
            aria-pressed={inspectorOpen && inspectorTab === 'transfers'}
            title={
              transferSummary && transferSummary.activeCount > 0
                ? `Open Transfers panel · ${transferSummary.activeCount} active, ${transferSummary.historyCount} in history`
                : 'Open Transfers panel'
            }
            onClick={openTransfersPanel}
          >
            <ArrowUpDown size={16.5} strokeWidth={1.9} className="nav-icon" />
            <span className="nav-label">Transfers</span>
            {transferSummary && transferSummary.activeCount > 0 ? (
              <span className="nav-count nav-count--live" title={`${transferSummary.activeCount} active`}>
                {transferSummary.activeCount}
              </span>
            ) : null}
          </button>
        </nav>

        <div className="section-head">
          <span className="section-label">Clouds</span>
          <button
            type="button"
            className="icon-btn icon-btn--xs"
            title="Add cloud"
            aria-label="Add cloud"
            onClick={() => openModal({ type: 'addCloud' })}
          >
            <Plus size={14} />
          </button>
        </div>

        <div className="cloud-list" role="list">
          {accounts.length === 0 ? (
            <p className="cloud-empty">No clouds connected yet.</p>
          ) : (
            accounts.map((acc) => {
              const active = loc.view === 'files' && loc.accountId === acc.id;
              const mounted = mountedAccounts.has(acc.id);
              return (
                <button
                  key={acc.id}
                  type="button"
                  role="listitem"
                  className={cx('cloud-row', active && 'is-active')}
                  title={`${acc.name} · ${providerName(acc.provider)}${mounted ? ' · mounted' : ''}`}
                  onClick={() => goToAccount(acc.id)}
                >
                  <span
                    className="cloud-dot"
                    style={{ background: `color-mix(in srgb, ${providerColor(acc.provider)} 16%, var(--card-solid))` }}
                  >
                    <ProviderGlyph provider={acc.provider} size={15} />
                  </span>
                  <span className="cloud-name">{acc.name}</span>
                  {mounted ? (
                    <span className="mount-chip">
                      <HardDrive size={9.5} strokeWidth={2.2} />
                      Mounted
                    </span>
                  ) : null}
                </button>
              );
            })
          )}
        </div>

        <button type="button" className="add-cloud-btn" onClick={() => openModal({ type: 'addCloud' })}>
          <Plus size={15} strokeWidth={2} />
          <span>Add cloud</span>
        </button>

        <button
          type="button"
          className={cx('mount-all-btn', allMounted && 'is-mounted')}
          onClick={handleMountAll}
          disabled={mountingAll || accounts.length === 0}
          title={
            accounts.length === 0
              ? 'Add a cloud before mounting'
              : allMounted
                ? 'All clouds is mounted — open Mounts'
                : 'Expose every cloud as one local drive'
          }
        >
          {mountingAll ? (
            <Loader2 size={15} className="spin" />
          ) : allMounted ? (
            <Check size={15} strokeWidth={2.3} />
          ) : (
            <HardDriveDownload size={15.5} strokeWidth={1.9} />
          )}
          <span>{allMounted ? 'All clouds mounted' : 'Mount all'}</span>
        </button>
      </div>

      <div className="sidebar-footer">
        <button
          type="button"
          className={cx('nav-item nav-item--settings', loc.view === 'settings' && 'is-active')}
          aria-current={loc.view === 'settings' ? 'page' : undefined}
          onClick={() => navigate({ view: 'settings', accountId: null, path: '/' })}
        >
          <Settings2 size={16.5} strokeWidth={1.9} className="nav-icon" />
          <span className="nav-label">Settings</span>
        </button>

        <button
          type="button"
          className="cache-mini"
          onClick={() => navigate({ view: 'settings', accountId: null, path: '/' })}
          title="Open storage &amp; cache settings"
        >
          <div className="cache-mini-top">
            <span className="cache-mini-title">
              <HardDrive size={12.5} strokeWidth={2} /> Local cache
            </span>
            <span className="cache-mini-val">
              {formatBytes(total)} <span className="cache-mini-of">of {formatBytes(stats?.cacheLimitBytes ?? 0)}</span>
            </span>
          </div>
          <div className="meter" role="img" aria-label={`Cache using ${formatBytes(total)} of ${formatBytes(stats?.cacheLimitBytes ?? 0)}`}>
            <span className="seg seg-pinned" style={{ width: seg(stats?.pinnedBytes) }} />
            <span className="seg seg-hot" style={{ width: seg(stats?.hotBytes) }} />
            <span className="seg seg-stream" style={{ width: seg(stats?.streamBytes) }} />
            <span className="seg seg-thumbs" style={{ width: seg(stats?.thumbnailBytes) }} />
            <span className="seg seg-staging" style={{ width: seg(stats?.stagingBytes) }} />
          </div>
        </button>

        {devTools ? (
          <div className="dev-panel" aria-label="Design preview controls">
            <div className="dev-panel-head">
              <span className="dev-badge">Preview</span>
              <span className="dev-hint">Dev only</span>
            </div>
            <div className="seg-control seg-control--full" role="group" aria-label="Platform skin">
              {SKINS.map((s) => (
                <button
                  key={s}
                  type="button"
                  className={cx('seg-btn', skin === s && 'is-active')}
                  onClick={() => previewSkin(s)}
                  title={`Preview the ${SKIN_LABEL[s]} skin`}
                >
                  {s === 'macos' ? 'macOS' : s === 'windows' ? 'Windows' : 'Linux'}
                </button>
              ))}
            </div>
            <div className="dev-row">
              <div className="seg-control dev-theme" role="group" aria-label="Theme">
                {THEMES.map((t) => {
                  const Icon = t.icon;
                  return (
                    <button
                      key={t.value}
                      type="button"
                      className={cx('seg-btn seg-btn--icon', themeMode === t.value && 'is-active')}
                      onClick={() => void setTheme(t.value)}
                      title={`${t.label} theme`}
                      aria-label={`${t.label} theme`}
                    >
                      <Icon size={13} />
                    </button>
                  );
                })}
              </div>
              <button
                type="button"
                className={cx('dev-toggle', transparencyOn && 'is-on')}
                onClick={() => void toggleTransparency()}
                title={transparencyOn ? 'Transparency effects on — click for solid surfaces' : 'Transparency effects off — click to enable glass'}
                aria-pressed={transparencyOn}
              >
                <Blend size={13.5} />
                <span>{transparencyOn ? 'Glass' : 'Solid'}</span>
              </button>
            </div>
          </div>
        ) : null}
      </div>
    </aside>
  );
}
