import { useEffect, useState } from 'react';
import {
  ArrowUpDown,
  Blend,
  ChevronDown,
  Clock3,
  Copy,
  Ellipsis,
  Files,
  FolderOpen,
  HardDrive,
  Monitor,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Plus,
  Settings2,
  Star,
  Sun,
  Trash2,
  Unplug,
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
  { view: 'transfers', label: 'Transfers', icon: ArrowUpDown },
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
    mountConfigs,
    stats,
    devTools,
    skin,
    themeMode,
    transparencyOn,
    transferSummary,
    navigate,
    goToAccount,
    openModal,
    copyText,
    sidebarCollapsed,
    toggleSidebar,
    previewSkin,
    setTheme,
    toggleTransparency,
  } = useApp();
  const providerName = (id: string): string => providers.find((p) => p.id === id)?.name ?? id;
  const providerColor = (id: string): string => providers.find((p) => p.id === id)?.color ?? '#0EA5E9';
  const mountedAccounts = new Set(mounts.filter((m) => m.scope !== 'all').map((m) => m.scope));
  const isAccountMounted = (id: string): boolean => mountedAccounts.has(id);
  // Mounted clouds first (colour, clickable); unmounted sink to the bottom.
  const orderedAccounts = [
    ...accounts.filter((a) => isAccountMounted(a.id)),
    ...accounts.filter((a) => !isAccountMounted(a.id)),
  ];

  // Footer cache/preview section collapse (Settings row stays visible).
  const [footerCollapsed, setFooterCollapsed] = useState(false);

  /* Per-cloud "⋯" menu (also right-click on a cloud row). */
  const [cloudMenu, setCloudMenu] = useState<{ accountId: string; x: number; y: number } | null>(null);
  const openCloudMenu = (accountId: string, x: number, y: number) => {
    const w = 208;
    const h = 184;
    setCloudMenu({
      accountId,
      x: Math.max(8, Math.min(x, window.innerWidth - w - 8)),
      y: Math.max(8, Math.min(y, window.innerHeight - h - 8)),
    });
  };
  useEffect(() => {
    if (!cloudMenu) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setCloudMenu(null);
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [cloudMenu]);
  const menuAccount = cloudMenu ? (accounts.find((a) => a.id === cloudMenu.accountId) ?? null) : null;
  const menuMount = menuAccount ? mounts.find((m) => m.scope === menuAccount.id) : undefined;
  const menuConfig = menuAccount ? mountConfigs.find((c) => c.scope === menuAccount.id) : undefined;
  const menuMounted = menuAccount ? isAccountMounted(menuAccount.id) : false;

  const limit = stats?.cacheLimitBytes || 1;
  const total = stats?.totalBytes ?? 0;
  const seg = (bytes: number | undefined): string => `${Math.min(100, Math.max(0, ((bytes ?? 0) / limit) * 100))}%`;

  return (
    <aside className="sidebar" aria-label="Sidebar">
      <div className="brand-row">
        <LogoMark size={29} />
        <div className="brand-text">
          <span className="brand-name">SkyFiles</span>
        </div>
        <button
          type="button"
          className="icon-btn icon-btn--xs sidebar-collapse-btn"
          aria-pressed={sidebarCollapsed}
          title={sidebarCollapsed ? 'Expand sidebar' : 'Collapse sidebar to icons'}
          aria-label={sidebarCollapsed ? 'Expand sidebar' : 'Collapse sidebar to icons'}
          onClick={toggleSidebar}
        >
          {sidebarCollapsed ? <PanelLeftOpen size={15} /> : <PanelLeftClose size={15} />}
        </button>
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
                title={sidebarCollapsed ? item.label : undefined}
                onClick={() => navigate({ view: item.view, accountId: null, path: '/' })}
              >
                <Icon size={16.5} strokeWidth={1.9} className="nav-icon" />
                <span className="nav-label">{item.label}</span>
                {item.view === 'mounts' && mounts.length > 0 ? (
                  <span className="nav-count">{mounts.length}</span>
                ) : null}
                {item.view === 'transfers' && transferSummary && transferSummary.activeCount > 0 ? (
                  <span className="nav-count nav-count--live" title={`${transferSummary.activeCount} active`}>
                    {transferSummary.activeCount}
                  </span>
                ) : null}
              </button>
            );
          })}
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
            orderedAccounts.map((acc) => {
              const active = loc.view === 'files' && loc.accountId === acc.id;
              const mounted = isAccountMounted(acc.id);
              return (
                <div
                  key={acc.id}
                  role="listitem"
                  className={cx('cloud-row', active && 'is-active', !mounted && 'is-unmounted')}
                  onContextMenu={(e) => {
                    e.preventDefault();
                    openCloudMenu(acc.id, e.clientX, e.clientY);
                  }}
                >
                  <button
                    type="button"
                    className="cloud-main"
                    disabled={!mounted}
                    title={
                      mounted
                        ? `${acc.name} · ${providerName(acc.provider)} · mounted`
                        : `${acc.name} · ${providerName(acc.provider)} · unmounted — mount it from the Mounts page`
                    }
                    onClick={() => goToAccount(acc.id)}
                  >
                    <span
                      className="cloud-dot"
                      style={{ background: `color-mix(in srgb, ${providerColor(acc.provider)} 16%, var(--card-solid))` }}
                    >
                      <ProviderGlyph provider={acc.provider} size={15} />
                    </span>
                    <span className="cloud-name">{acc.name}</span>
                  </button>
                  <button
                    type="button"
                    className={cx('icon-btn icon-btn--xs cloud-more', cloudMenu?.accountId === acc.id && 'is-on')}
                    title={`More actions for ${acc.name}`}
                    aria-label={`More actions for ${acc.name}`}
                    aria-haspopup="menu"
                    aria-expanded={cloudMenu?.accountId === acc.id}
                    onClick={(e) => {
                      e.stopPropagation();
                      const r = e.currentTarget.getBoundingClientRect();
                      openCloudMenu(acc.id, r.right - 208, r.bottom + 6);
                    }}
                  >
                    <Ellipsis size={15} />
                  </button>
                </div>
              );
            })
          )}
        </div>

        <button type="button" className="add-cloud-btn" title="Add cloud" onClick={() => openModal({ type: 'addCloud' })}>
          <Plus size={15} strokeWidth={2} />
          <span>Add cloud</span>
        </button>

      </div>

      <div className="sidebar-footer">
        <button
          type="button"
          className={cx('nav-item nav-item--settings', loc.view === 'settings' && 'is-active')}
          aria-current={loc.view === 'settings' ? 'page' : undefined}
          title={sidebarCollapsed ? 'Settings' : undefined}
          onClick={() => navigate({ view: 'settings', accountId: null, path: '/' })}
        >
          <Settings2 size={16.5} strokeWidth={1.9} className="nav-icon" />
          <span className="nav-label">Settings</span>
        </button>

        <div className={cx('sidebar-footer-extra', footerCollapsed && 'is-collapsed')}>
          <div className="sidebar-footer-extra-inner">
        <button
          type="button"
          className="cache-mini"
          onClick={() => navigate({ view: 'settings', accountId: null, path: '/' })}
          title="Open storage &amp; cache settings"
        >
          <div className="cache-mini-top">
            <span className="cache-mini-title">
              <HardDrive size={12.5} strokeWidth={2} /> <span>Local cache</span>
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
        </div>
        <button
          type="button"
          className={cx('icon-btn icon-btn--xs sidebar-section-toggle', footerCollapsed && 'is-collapsed')}
          aria-expanded={!footerCollapsed}
          title={footerCollapsed ? 'Show cache & preview section' : 'Collapse cache & preview section'}
          aria-label={footerCollapsed ? 'Show cache and preview section' : 'Collapse cache and preview section'}
          onClick={() => setFooterCollapsed((v) => !v)}
        >
          <ChevronDown size={16} />
        </button>
      </div>

      {cloudMenu && menuAccount ? (
        <>
          <div
            className="cloud-menu-backdrop"
            onMouseDown={() => setCloudMenu(null)}
            onContextMenu={(e) => {
              e.preventDefault();
              setCloudMenu(null);
            }}
          />
          <div className="menu cloud-menu" role="menu" aria-label={`Actions for ${menuAccount.name}`} style={{ left: cloudMenu.x, top: cloudMenu.y }}>
            <div className="menu-label" title={menuAccount.name}>{menuAccount.name}</div>
            <button
              type="button"
              role="menuitem"
              className="menu-item"
              disabled={!menuMounted}
              title={menuMounted ? undefined : 'Unmounted — mount it from the Mounts page'}
              onClick={() => {
                setCloudMenu(null);
                goToAccount(menuAccount.id);
              }}
            >
              <span className="menu-item-icon"><FolderOpen size={14.5} /></span>
              <span className="menu-item-label">Open cloud</span>
            </button>
            <button
              type="button"
              role="menuitem"
              className="menu-item"
              disabled={!menuMount}
              title={menuMount ? 'Unmount this cloud (its mount configuration is kept)' : 'Not mounted'}
              onClick={() => {
                if (!menuMount) return;
                const mount = menuMount;
                setCloudMenu(null);
                openModal({ type: 'unmountMount', mount });
              }}
            >
              <span className="menu-item-icon"><Unplug size={14.5} /></span>
              <span className="menu-item-label">Unmount</span>
            </button>
            <button
              type="button"
              role="menuitem"
              className="menu-item is-danger"
              disabled={Boolean(menuMount) || !menuConfig}
              title={
                menuMount
                  ? 'Unmount first, then delete the mount configuration'
                  : !menuConfig
                    ? 'No saved mount configuration for this cloud'
                    : 'Delete the saved mount configuration from this computer (cloud files are not touched)'
              }
              onClick={() => {
                if (!menuConfig) return;
                const config = menuConfig;
                setCloudMenu(null);
                openModal({ type: 'deleteMountConfig', config });
              }}
            >
              <span className="menu-item-icon"><Trash2 size={14.5} /></span>
              <span className="menu-item-label">Delete mount…</span>
            </button>
            <button
              type="button"
              role="menuitem"
              className="menu-item"
              onClick={() => {
                const name = menuAccount.name;
                setCloudMenu(null);
                void copyText(`/${name}`, 'Path');
              }}
            >
              <span className="menu-item-icon"><Copy size={14.5} /></span>
              <span className="menu-item-label">Copy path</span>
            </button>
          </div>
        </>
      ) : null}
    </aside>
  );
}
