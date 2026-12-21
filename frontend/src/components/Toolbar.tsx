import { useEffect, useMemo, useRef, type ChangeEvent, type CSSProperties } from 'react';
import {
  ChevronLeft,
  ChevronRight,
  FolderPlus,
  LayoutGrid,
  List,
  ListChecks,
  Loader2,
  Minus,
  Search,
  Square,
  Star,
  Upload,
  X,
} from 'lucide-react';
import { api, type UploadFileMeta, type ViewName } from '../api';
import { cx } from '../lib/cx';
import { useSegPill } from '../lib/useSegPill';
import { modKey } from '../lib/format';
import { useApp } from '../state/store';
import { ProviderGlyph } from './ProviderGlyph';

const PAGE_TITLES: Record<Exclude<ViewName, 'files'>, string> = {
  favorites: 'Favorites',
  recent: 'Recent',
  mounts: 'Mounts',
  transfers: 'Transfers',
  settings: 'Settings',
};

export function Toolbar() {
  const {
    loc,
    accounts,
    searchQuery,
    searchActive,
    searching,
    searchInputRef,
    canBack,
    canForward,
    skin,
    viewMode,
    currentFolder,
    folderLockedBy,
    uploading,
    transfers,
    goBack,
    goForward,
    navigate,
    goToAccount,
    changeSearch,
    clearSearch,
    setViewMode,
    selectMode,
    toggleSelectMode,
    toggleFavorite,
    openModal,
    uploadToCurrent,
    pushToast,
  } = useApp();
  const viewPill = useSegPill(viewMode === 'grid' ? 0 : 1);

  const fileInputRef = useRef<HTMLInputElement>(null);
  const crumbsRef = useRef<HTMLDivElement>(null);
  const currentAccount = accounts.find((a) => a.id === loc.accountId) ?? null;

  const crumbs = useMemo(() => {
    const out: { key: string; label: string; onClick?: () => void; icon?: 'all' | 'cloud'; current?: boolean }[] = [];
    out.push({
      key: 'root',
      label: 'All files',
      icon: 'all',
      current: !currentAccount,
      onClick: () => navigate({ view: 'files', accountId: null, path: '/' }),
    });
    if (currentAccount) {
      out.push({
        key: `acc-${currentAccount.id}`,
        label: currentAccount.name,
        icon: 'cloud',
        current: loc.path === '/',
        onClick: () => goToAccount(currentAccount.id),
      });
      const segments = loc.path.split('/').filter(Boolean);
      let acc = '';
      segments.forEach((segment, index) => {
        acc += `/${segment}`;
        const targetPath = acc;
        const isLast = index === segments.length - 1;
        out.push({
          key: `seg-${targetPath}`,
          label: segment,
          current: isLast,
          onClick: () => navigate({ view: 'files', accountId: currentAccount.id, path: targetPath }),
        });
      });
    }
    return out;
  }, [currentAccount, loc.path, navigate, goToAccount]);

  useEffect(() => {
    const el = crumbsRef.current;
    if (el) el.scrollLeft = el.scrollWidth;
  }, [loc.accountId, loc.path, loc.view, searchActive]);

  const isFiles = loc.view === 'files';
  const showPath = isFiles && !searchActive;
  const showFileActions = isFiles && !searchActive;
  // Explicit multi-select mode: only where there are items to pick.
  const showSelectButton =
    (isFiles && (!!loc.accountId || searchActive)) || loc.view === 'favorites';
  const showViewToggle = isFiles || loc.view === 'favorites';
  // The inspector toggle is available in every view, matching the pane
  // itself (see AppShell): it must not vanish on Recent/Mounts/Settings.

  const writeBlockReason = !loc.accountId
    ? 'Open a cloud first — uploads land in the folder you are viewing.'
    : folderLockedBy
      ? `Paused: “${folderLockedBy.name}” is open in another app.`
      : '';
  const canWrite = showFileActions && !!loc.accountId && !folderLockedBy && !uploading;

  const onPickFiles = (e: ChangeEvent<HTMLInputElement>) => {
    const list = Array.from(e.target.files ?? []);
    e.target.value = '';
    if (!list.length) return;
    const metas: UploadFileMeta[] = list.map((f) => ({ name: f.name, size: f.size, type: f.type, rawFile: f }));
    void uploadToCurrent(metas);
  };

  const handleStar = () => {
    if (!currentFolder) {
      pushToast('info', 'Open a folder first', 'At a cloud’s top level there is no folder to star yet.');
      return;
    }
    void toggleFavorite(currentFolder);
  };

  const openUploadDialog = () => {
    if (!canWrite) {
      if (writeBlockReason) pushToast(loc.accountId ? 'lock' : 'info', 'Uploads are unavailable here', writeBlockReason);
      return;
    }
    fileInputRef.current?.click();
  };

  const openNewFolder = () => {
    if (!canWrite) {
      if (writeBlockReason) pushToast(loc.accountId ? 'lock' : 'info', 'New folders are unavailable here', writeBlockReason);
      return;
    }
    openModal({ type: 'newFolder' });
  };

  const activeUploads = transfers.filter(
    (t) => t.kind === 'upload' && (t.status === 'running' || t.status === 'verifying' || t.status === 'queued'),
  );
  const uploadPct =
    uploading && activeUploads.length && activeUploads.every((t) => t.totalBytes > 0)
      ? Math.min(
          1,
          activeUploads.reduce((a, t) => a + t.transferredBytes, 0) /
            Math.max(1, activeUploads.reduce((a, t) => a + t.totalBytes, 0)),
        )
      : null;

  return (
    <header className="toolbar" aria-label="Toolbar">
      {/* Fake window controls are a browser-preview affordance only. In the
          real desktop build the native frame already draws them (macOS
          HiddenInset traffic lights; Windows/Linux titlebar captions), so
          rendering our own copies stacked two sets of buttons. On macOS we
          render an empty spacer instead, keeping toolbar content clear of
          the native inset buttons. */}
      {skin === 'macos' ? (
        api.kind === 'mock' ? (
          <div className="traffic-lights" aria-hidden="true" title="Window controls are drawn by the native frame in the desktop build">
            <span className="tl tl-close" />
            <span className="tl tl-min" />
            <span className="tl tl-zoom" />
          </div>
        ) : (
          <div className="traffic-lights-spacer" aria-hidden="true" />
        )
      ) : api.kind === 'mock' ? (
        <div className="caption-buttons" aria-label="Window controls (preview)">
          <button
            type="button"
            className="caption-btn"
            title="Minimize (native frame in desktop build)"
            onClick={() => pushToast('info', 'Window controls are handled by the native frame', 'Minimize, maximize and close come from the desktop window in the real build.')}
          >
            <Minus size={14} strokeWidth={1.6} />
          </button>
          <button
            type="button"
            className="caption-btn"
            title="Maximize (native frame in desktop build)"
            onClick={() => pushToast('info', 'Window controls are handled by the native frame', 'Minimize, maximize and close come from the desktop window in the real build.')}
          >
            <Square size={11} strokeWidth={1.6} />
          </button>
          <button
            type="button"
            className="caption-btn caption-btn--close"
            title="Close to tray (native frame in desktop build)"
            onClick={() =>
              pushToast('info', 'Close keeps mounts running', 'In the desktop build this closes the window to the tray while SkyFiles Engine keeps serving your mounts.')
            }
          >
            <X size={14} strokeWidth={1.6} />
          </button>
        </div>
      ) : null}

      <div className="toolbar-left">
        <div className="tb-nav">
          <button
            type="button"
            className="icon-btn"
            onClick={goBack}
            disabled={!canBack}
            title={searchActive ? 'Clear search' : 'Back'}
            aria-label="Back"
          >
            <ChevronLeft size={18} />
          </button>
          <button
            type="button"
            className="icon-btn"
            onClick={goForward}
            disabled={!canForward}
            title="Forward"
            aria-label="Forward"
          >
            <ChevronRight size={18} />
          </button>
        </div>

        {showPath ? (
          <div className="crumbs" ref={crumbsRef} aria-label="Breadcrumb">
            {crumbs.map((crumb, index) => (
              <span className="crumb-wrap" key={crumb.key}>
                {index > 0 ? <ChevronRight size={13} className="crumb-sep" aria-hidden="true" /> : null}
                <button
                  type="button"
                  className={cx('crumb', crumb.current && 'is-current')}
                  onClick={crumb.onClick}
                  title={crumb.label}
                  aria-current={crumb.current ? 'location' : undefined}
                >
                  {crumb.icon === 'all' ? <span className="crumb-glyph crumb-glyph--all" /> : null}
                  {crumb.icon === 'cloud' && currentAccount ? (
                    <ProviderGlyph provider={currentAccount.provider} size={14} />
                  ) : null}
                  <span className="crumb-text">{crumb.label}</span>
                </button>
              </span>
            ))}
          </div>
        ) : (
          <div className="toolbar-title">
            {searchActive ? 'Search' : loc.view === 'files' ? 'All files' : PAGE_TITLES[loc.view]}
          </div>
        )}
      </div>

      <div
        className={cx('tb-search', searchActive && 'is-active')}
        onClick={() => {
          // Collapsed search icon (small widths): clicking it expands by focusing the input.
          if (window.matchMedia('(max-width: 1140px)').matches) searchInputRef.current?.focus();
        }}
      >
        {searching ? <Loader2 size={15} className="spin tb-search-icon" /> : <Search size={15} className="tb-search-icon" />}
        <input
          ref={searchInputRef}
          type="text"
          value={searchQuery}
          onChange={(e) => changeSearch(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Escape') {
              e.stopPropagation();
              clearSearch();
              (e.target as HTMLInputElement).blur();
            } else if (e.key === 'Enter') {
              (e.target as HTMLInputElement).blur();
            }
          }}
          placeholder="Search files"
          title="Search files and clouds"
          aria-label="Search files and clouds"
          spellCheck={false}
          autoComplete="off"
        />
        {searchQuery ? (
          <button type="button" className="tb-search-clear" onClick={clearSearch} aria-label="Clear search" title="Clear search">
            <X size={13} />
          </button>
        ) : (
          <kbd className="kbd tb-search-kbd">{modKey(skin)} K</kbd>
        )}
      </div>

      <div className="toolbar-actions">
        {showFileActions ? (
          <button
            type="button"
            className={cx('icon-btn tools-hide-narrow', currentFolder?.favorite && 'is-starred')}
            onClick={handleStar}
            aria-pressed={Boolean(currentFolder?.favorite)}
            title={
              !currentFolder
                ? 'Open a folder to favorite it'
                : currentFolder.favorite
                  ? 'Remove this folder from favorites'
                  : 'Add this folder to favorites'
            }
            aria-label="Favorite current folder"
          >
            <Star size={17} fill={currentFolder?.favorite ? 'currentColor' : 'none'} strokeWidth={1.9} />
          </button>
        ) : null}

        {showViewToggle ? (
          <div
            className="seg-control seg-control--icons seg-has-pill"
            role="group"
            aria-label="View mode"
            ref={viewPill.ref}
          >
            <span className="seg-pill" style={viewPill.pillStyle} aria-hidden="true" />
            <button
              type="button"
              data-seg
              className={cx('seg-btn seg-btn--icon', viewMode === 'grid' && 'is-active')}
              onClick={() => setViewMode('grid')}
              title="Grid view"
              aria-label="Grid view"
              aria-pressed={viewMode === 'grid'}
            >
              <LayoutGrid size={15} />
            </button>
            <button
              type="button"
              data-seg
              className={cx('seg-btn seg-btn--icon', viewMode === 'list' && 'is-active')}
              onClick={() => setViewMode('list')}
              title="List view"
              aria-label="List view"
              aria-pressed={viewMode === 'list'}
            >
              <List size={15.5} />
            </button>
          </div>
        ) : null}

        {showSelectButton ? (
          <>
            <span className="tb-divider" aria-hidden="true" />
            <button
              type="button"
              className={cx('btn btn-secondary tb-btn tb-select', selectMode && 'is-on')}
              onClick={toggleSelectMode}
              aria-pressed={selectMode}
              title={selectMode ? 'Done selecting — click items to add or remove them' : 'Select multiple items'}
              aria-label={selectMode ? 'Done selecting' : 'Select multiple items'}
            >
              <ListChecks size={15} />
              <span className="btn-text">{selectMode ? 'Done' : 'Select'}</span>
            </button>
          </>
        ) : showFileActions ? (
          <span className="tb-divider" aria-hidden="true" />
        ) : null}

        {showFileActions ? (
          <>
            <button
              type="button"
              className={cx('btn btn-secondary tb-btn', !canWrite && 'is-blocked')}
              onClick={openUploadDialog}
              title={canWrite ? 'Upload files to this folder' : writeBlockReason}
              aria-disabled={!canWrite}
              aria-label="Upload files"
              data-busy={uploading || undefined}
              data-progress={uploadPct !== null ? '' : undefined}
              style={uploadPct !== null ? ({ '--progress': uploadPct } as CSSProperties) : undefined}
            >
              {uploading ? <Loader2 size={15} className="spin" /> : <Upload size={15} />}
              <span className="btn-text">Upload</span>
            </button>
            <button
              type="button"
              className={cx('icon-btn', !canWrite && 'is-blocked')}
              onClick={openNewFolder}
              title={canWrite ? 'New folder' : writeBlockReason}
              aria-disabled={!canWrite}
              aria-label="New folder"
            >
              <FolderPlus size={17.5} strokeWidth={1.85} />
            </button>
          </>
        ) : null}

      </div>

      <input ref={fileInputRef} type="file" multiple hidden onChange={onPickFiles} aria-hidden="true" tabIndex={-1} />
    </header>
  );
}
