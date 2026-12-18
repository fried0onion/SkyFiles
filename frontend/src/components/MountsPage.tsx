import { Copy, ExternalLink, FolderOpen, Globe, HardDrive, HardDriveDownload, Info, Plus, Terminal, Unplug } from 'lucide-react';
import type { MountRecord } from '../api';
import { cx } from '../lib/cx';
import { elapsedSince, pluralize } from '../lib/format';
import { useApp } from '../state/store';
import { EmptyState } from './EmptyState';
import { ProviderGlyph } from './ProviderGlyph';

function MountCard({ mount }: { mount: MountRecord }) {
  const { accounts, providers, navigate, copyText, unmountMount, pushToast } = useApp();
  const isAll = mount.scope === 'all';
  const account = accounts.find((a) => a.id === mount.scope) ?? null;
  const spec = providers.find((p) => p.id === account?.provider);
  const isFuse = mount.mode === 'fuse';
  const stackAccounts = isAll ? accounts.slice(0, 3) : [];
  const locLabel = isFuse ? 'Mount path' : 'WebDAV URL';
  const started = elapsedSince(mount.startedAt);

  const handleOpen = () => {
    if (isFuse) {
      pushToast('info', 'Opening in file manager', `Revealing “${mount.location}”. (Demo — no real drive is attached in the browser.)`);
    } else {
      pushToast('info', 'Opening in browser', `${mount.location} is served by SkyFiles Engine on this computer while the mount is active.`);
    }
  };

  const goToFiles = () => {
    if (isAll) navigate({ view: 'files', accountId: null, path: '/' });
    else navigate({ view: 'files', accountId: mount.scope, path: '/' });
  };

  return (
    <article className="mount-card">
      <div className="mount-top">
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
        <div className="mount-title">
          <h3 title={mount.scopeName}>{mount.scopeName}</h3>
          <p>
            {isAll
              ? `All clouds · ${pluralize(accounts.length, 'account')} in one drive`
              : `${spec?.name ?? account?.name ?? 'Cloud'} · one account`}
          </p>
        </div>
        <span className="status-chip">
          <span className="status-dot" />
          Live
        </span>
      </div>

      <div className="mount-mode-row">
        <span className={cx('mode-chip', isFuse ? 'mode-chip--fuse' : 'mode-chip--webdav')}>
          {isFuse ? <HardDrive size={12.5} /> : <Globe size={12.5} />}
          {isFuse ? 'FUSE' : 'WebDAV'}
          <span className="mode-chip-sub">{isFuse ? 'local drive' : 'local share'}</span>
        </span>
        <span className="mount-since" title={new Date(mount.startedAt).toLocaleString()}>
          Running {started}
          {mount.pid ? ` · PID ${mount.pid}` : ''}
        </span>
      </div>

      <div className="mount-location">
        <div className="mount-location-text">
          <span className="loc-label">{locLabel}</span>
          <code title={mount.location}>{mount.location}</code>
        </div>
        <div className="mount-location-actions">
          <button
            type="button"
            className="icon-btn icon-btn--sm"
            onClick={() => void copyText(mount.location, locLabel)}
            title={`Copy ${locLabel.toLowerCase()}`}
            aria-label={`Copy ${locLabel.toLowerCase()}`}
          >
            <Copy size={14.5} />
          </button>
          <button
            type="button"
            className="icon-btn icon-btn--sm"
            onClick={handleOpen}
            title={isFuse ? 'Open in file manager' : 'Open in browser'}
            aria-label={isFuse ? 'Open in file manager' : 'Open in browser'}
          >
            <ExternalLink size={14.5} />
          </button>
        </div>
      </div>

      {isFuse ? (
        <p className="mount-note">
          <Info size={13} />
          <span>
            Read &amp; write. Uses the {mount.location.startsWith('~') ? 'local' : 'system'} FUSE driver — WinFsp on Windows, macFUSE on macOS,
            kernel FUSE on Linux.
          </span>
        </p>
      ) : (
        <p className="mount-note">
          <Info size={13} />
          <span>
            Sign in as <code>{mount.username ?? 'skyfiles'}</code>
            {mount.token ? (
              <>
                {' '}
                with token <code className="token-code">{mount.token.slice(0, 7)}…{mount.token.slice(-4)}</code>
                <button
                  type="button"
                  className="inline-copy"
                  onClick={() => void copyText(mount.token ?? '', 'Access token')}
                  title="Copy access token"
                >
                  <Copy size={11.5} /> Copy token
                </button>
              </>
            ) : null}
          </span>
        </p>
      )}

      <div className="mount-foot">
        <button type="button" className="btn btn-ghost btn-sm" onClick={goToFiles}>
          <FolderOpen size={14.5} /> Open in files
        </button>
        <span className="mount-foot-spacer" />
        <button type="button" className="btn btn-ghost btn-sm btn-danger-ghost" onClick={() => void unmountMount(mount.id)}>
          <Unplug size={14.5} /> Unmount
        </button>
      </div>
    </article>
  );
}

export function MountsPage() {
  const { mounts, accounts, loc, openModal, mountAll, pushToast } = useApp();

  const goNewMount = () => {
    // Let the dialog pick a sensible default scope (an unmounted account if
    // "All clouds" is already live).
    openModal({ type: 'mount', scope: loc.view === 'files' && loc.accountId ? loc.accountId : undefined });
  };

  const handleMountAll = async () => {
    const existing = mounts.find((m) => m.scope === 'all');
    if (existing) {
      pushToast('info', 'All clouds is already mounted', `Live at ${existing.location}`);
      return;
    }
    await mountAll();
  };

  return (
    <div className="page-scroll">
      <div className="page-head">
        <div>
          <h1 className="page-title">Mounts</h1>
          <p className="page-sub">
            {mounts.length > 0
              ? `${pluralize(mounts.length, 'active mount')} · clouds exposed as drives on this computer`
              : 'Clouds exposed as local drives and WebDAV shares'}
          </p>
        </div>
        <div className="page-head-actions">
          <button type="button" className="btn btn-primary" onClick={goNewMount}>
            <Plus size={16} /> New mount
          </button>
        </div>
      </div>

      {mounts.length === 0 ? (
        <div className="panel panel--empty">
          <EmptyState
            art="mounts"
            title="No mounts yet"
            body="Mount all your clouds at once or pick a single account. A mount appears as a normal drive in your file manager and stays available while SkyFiles runs in the tray."
          >
            <button type="button" className="btn btn-primary" onClick={() => void handleMountAll()}>
              <HardDriveDownload size={15.5} /> Mount all clouds
            </button>
            <button type="button" className="btn btn-secondary" onClick={goNewMount}>
              <Plus size={15} /> Choose a scope
            </button>
          </EmptyState>
        </div>
      ) : (
        <div className="mount-grid">
          {mounts.map((mount) => (
            <MountCard key={mount.id} mount={mount} />
          ))}
        </div>
      )}

      <section className="mount-info" aria-label="How mounts run">
        <div className="mount-info-head">
          <span className="mount-info-icon">
            <Terminal size={16} />
          </span>
          <div>
            <h2>Mounts keep running in the tray</h2>
            <p>
              Mounts keep running in the tray after you close the window. SkyFiles Engine (<code>skyfilesd</code>) serves them, so your
              drives and WebDAV shares stay available without a window open.
            </p>
          </div>
        </div>
        <div className="mount-info-grid">
          <div className="mount-info-item">
            <span className="mount-info-badge">
              <HardDrive size={13} />
            </span>
            <h3>FUSE drives</h3>
            <p>Native drives that every app can read and write. They need WinFsp on Windows or macFUSE on macOS; Linux uses the kernel FUSE driver.</p>
          </div>
          <div className="mount-info-item">
            <span className="mount-info-badge">
              <Globe size={13} />
            </span>
            <h3>WebDAV fallback</h3>
            <p>No kernel drivers required. SkyFiles Engine serves a local WebDAV URL that Finder, Explorer or any WebDAV client can connect to.</p>
          </div>
          <div className="mount-info-item">
            <span className="mount-info-badge">
              <Unplug size={13} />
            </span>
            <h3>Unmount any time</h3>
            <p>Unmounting ejects the drive right away. Cached files stay in the local cache until you clear them from Storage &amp; Cache.</p>
          </div>
        </div>
        <div className="mount-info-foot">
          Only clouds not already mounted can be added — {accounts.length === 0 ? 'connect a cloud first' : `${mounts.length} of ${accounts.length + 1} scopes are live`}.
        </div>
      </section>
    </div>
  );
}
