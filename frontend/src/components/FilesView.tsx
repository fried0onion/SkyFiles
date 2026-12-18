import { useEffect, useRef, useState, type ChangeEvent, type DragEvent, type MouseEvent } from 'react';
import {
  ArrowDown,
  ArrowRight,
  ArrowUp,
  Check,
  ChevronDown,
  Copy,
  Download,
  FolderPlus,
  HardDriveDownload,
  Info,
  Loader2,
  LockKeyhole,
  Pencil,
  Pin,
  Plus,
  Search,
  ShieldCheck,
  Sparkles,
  Star,
  Trash2,
  Upload,
  X,
} from 'lucide-react';
import type { SortKey, UploadFileMeta } from '../api';
import { cx } from '../lib/cx';
import { pluralize } from '../lib/format';
import { useApp } from '../state/store';
import { EmptyState } from './EmptyState';
import { FileGrid, FileList, FilesSkeleton } from './FileItems';
import { ProviderGlyph } from './ProviderGlyph';

const SORT_OPTIONS: { key: SortKey; label: string }[] = [
  { key: 'name', label: 'Name' },
  { key: 'size', label: 'Size' },
  { key: 'modified', label: 'Modified' },
  { key: 'kind', label: 'Kind' },
];

/* ------------------------------------------------------------------ */
/* Sort dropdown                                                       */
/* ------------------------------------------------------------------ */

function SortMenu() {
  const { sortKey, sortDir, setSort } = useApp();
  const [open, setOpen] = useState(false);
  const ref = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: globalThis.MouseEvent) => {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setOpen(false);
    };
    document.addEventListener('mousedown', onDown);
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('mousedown', onDown);
      document.removeEventListener('keydown', onKey);
    };
  }, [open]);

  const activeLabel = SORT_OPTIONS.find((o) => o.key === sortKey)?.label ?? 'Name';
  const DirIcon = sortDir === 'asc' ? ArrowUp : ArrowDown;

  return (
    <div className="sort-menu" ref={ref}>
      <button
        type="button"
        className={cx('btn btn-secondary btn-sm sort-trigger', open && 'is-open')}
        onClick={() => setOpen((v) => !v)}
        aria-haspopup="menu"
        aria-expanded={open}
        title="Sort items"
      >
        <span className="sort-label">Sort</span>
        <span className="sort-value">{activeLabel}</span>
        <DirIcon size={13} strokeWidth={2.2} />
        <ChevronDown size={13} className="sort-chev" />
      </button>
      {open ? (
        <div className="menu sort-dropdown" role="menu" aria-label="Sort by">
          <div className="menu-label">Sort by</div>
          {SORT_OPTIONS.map((opt) => {
            const active = opt.key === sortKey;
            return (
              <button
                key={opt.key}
                type="button"
                role="menuitemradio"
                aria-checked={active}
                className={cx('menu-item', active && 'is-active')}
                onClick={() => setSort(opt.key)}
              >
                <span className="menu-item-icon">{active ? <Check size={14} /> : null}</span>
                <span className="menu-item-label">{opt.label}</span>
                {active ? (
                  <span className="menu-item-hint">{sortDir === 'asc' ? 'Ascending' : 'Descending'}</span>
                ) : null}
              </button>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Selection action bar                                                */
/* ------------------------------------------------------------------ */

function SelectionBar() {
  const {
    selectedFiles,
    folderLockedBy,
    togglePinSelection,
    toggleFavoriteSelection,
    downloadSelection,
    copyPathSelection,
    openModal,
    clearSelection,
  } = useApp();

  const count = selectedFiles.length;
  if (!count) return null;
  const anyLocked = selectedFiles.some((f) => f.lock);
  const allDirs = selectedFiles.every((f) => f.isDir);
  const allPinned = selectedFiles.every((f) => f.pinned);
  const allFav = selectedFiles.every((f) => f.favorite);
  const single = selectedFiles[count - 1];
  const deleteBlocked = anyLocked
    ? 'Locked files can’t be deleted while they are open.'
    : folderLockedBy
      ? `Deleting is paused while “${folderLockedBy.name}” is open in another app.`
      : '';

  return (
    <div className="selection-bar" role="toolbar" aria-label="Selection actions">
      <div className="selection-count">
        <span className="selection-pill">{count}</span>
        <span className="selection-label">selected</span>
        <span className="selection-name" title={single?.name}>
          {count === 1 ? single?.name : `${count} items`}
        </span>
      </div>
      <div className="selection-actions">
        <button type="button" className="btn btn-ghost btn-sm" onClick={() => void downloadSelection()} title="Download selected files">
          <Download size={14} />
          <span className="btn-text">Download</span>
        </button>
        <button
          type="button"
          className="btn btn-ghost btn-sm"
          onClick={() => void togglePinSelection()}
          disabled={allDirs}
          title={allDirs ? 'Folders stay on demand — pin individual files.' : allPinned ? 'Remove offline copies' : 'Keep selected files on this device for offline access'}
        >
          <Pin size={14} />
          <span className="btn-text">{allPinned ? 'Remove offline' : 'Pin offline'}</span>
        </button>
        <button type="button" className="btn btn-ghost btn-sm" onClick={() => void toggleFavoriteSelection()} title={allFav ? 'Remove from favorites' : 'Add to favorites'}>
          <Star size={14} fill={allFav ? 'currentColor' : 'none'} />
          <span className="btn-text">{allFav ? 'Unfavorite' : 'Favorite'}</span>
        </button>
        <button
          type="button"
          className="btn btn-ghost btn-sm"
          disabled={count !== 1 || anyLocked}
          title={
            count !== 1
              ? 'Select a single item to rename it.'
              : anyLocked
                ? 'Locked files can’t be renamed while they are open.'
                : 'Rename…'
          }
          onClick={() => count === 1 && !anyLocked && openModal({ type: 'rename', file: single })}
        >
          <Pencil size={14} />
          <span className="btn-text">Rename</span>
        </button>
        <button type="button" className="btn btn-ghost btn-sm" onClick={() => void copyPathSelection()} title="Copy full SkyFiles path">
          <Copy size={14} />
          <span className="btn-text">Copy path</span>
        </button>
        <button
          type="button"
          className="btn btn-ghost btn-sm btn-danger-ghost"
          disabled={Boolean(deleteBlocked)}
          title={deleteBlocked || 'Delete selected items…'}
          onClick={() => openModal({ type: 'delete', files: selectedFiles })}
        >
          <Trash2 size={14} />
          <span className="btn-text">Delete</span>
        </button>
      </div>
      <button type="button" className="icon-btn icon-btn--xs selection-clear" onClick={clearSelection} title="Clear selection" aria-label="Clear selection">
        <X size={14} />
      </button>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Borderless drop helpers                                             */
/* ------------------------------------------------------------------ */

function useUploadPicker() {
  const { uploadToCurrent } = useApp();
  const inputRef = useRef<HTMLInputElement>(null);
  const onPick = (e: ChangeEvent<HTMLInputElement>) => {
    const list = Array.from(e.target.files ?? []);
    e.target.value = '';
    if (!list.length) return;
    const metas: UploadFileMeta[] = list.map((f) => ({ name: f.name, size: f.size, type: f.type, rawFile: f }));
    void uploadToCurrent(metas);
  };
  const openPicker = () => inputRef.current?.click();
  return { inputRef, onPick, openPicker };
}

/* ------------------------------------------------------------------ */
/* Search results                                                      */
/* ------------------------------------------------------------------ */

function SearchView() {
  const { searchQuery, searching, orderedFiles, searchResults, viewMode, loading, clearSearch, clearSelection } = useApp();
  const query = searchQuery.trim();
  const busy = searching || (loading && searchResults.length === 0);
  const count = orderedFiles.length;

  const sub = busy
    ? `Searching every cloud for “${query}”…`
    : count === 0
      ? `No matches for “${query}”`
      : `${pluralize(count, 'match', 'matches')} for “${query}” across every cloud`;

  return (
    <div className="files-view">
      <div className="files-head">
        <div className="files-head-text">
          <h1 className="page-title">Search results</h1>
          <p className="page-sub">{sub}</p>
        </div>
        {count > 0 && !busy ? (
          <div className="files-head-tools">
            <SortMenu />
          </div>
        ) : null}
      </div>
      <div
        className="files-scroll"
        onClick={(e) => {
          if (!(e.target as HTMLElement).closest('[data-file-item]')) clearSelection();
        }}
      >
        {busy && count === 0 ? (
          <FilesSkeleton viewMode={viewMode} cards={6} />
        ) : count === 0 ? (
          <EmptyState
            art="search"
            title={`No matches for “${query}”`}
            body="Search looks at file and folder names across every connected cloud. Try a shorter word, or check for a different spelling."
          >
            <button type="button" className="btn btn-secondary" onClick={clearSearch}>
              <X size={15} /> Clear search
            </button>
          </EmptyState>
        ) : viewMode === 'grid' ? (
          <FileGrid files={orderedFiles} />
        ) : (
          <FileList files={orderedFiles} />
        )}
      </div>
      {count > 0 ? (
        <div className="files-foot">
          <span>
            {pluralize(count, 'result')}
            <span className="foot-sep">·</span>
            Double-click a file to preview it, or right-click for more actions
          </span>
          <span className="foot-note">
            <Search size={12} /> Global search across all clouds
          </span>
        </div>
      ) : null}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* All files root (cloud cards)                                        */
/* ------------------------------------------------------------------ */

function accountHint(file: AccountLike): string {
  const c = file.config ?? {};
  if (c.account) return c.account;
  if (c.bucket) return c.region ? `${c.bucket} · ${c.region}` : c.bucket;
  if (c.url) return c.url.replace(/^https?:\/\//, '').replace(/\/$/, '');
  if (c.root) return c.root;
  return 'Connected';
}

type AccountLike = { id: string; name: string; provider: string; config: Record<string, string> };

function AllFilesRoot() {
  const { accounts, providers, mounts, loc, navigate, goToAccount, openModal, addCloud, toastError, pushToast } = useApp();
  const [demoBusy, setDemoBusy] = useState(false);

  const providerOf = (id: string) => providers.find((p) => p.id === id);
  const mountedScopes = new Set(mounts.map((m) => m.scope));
  const allMounted = mountedScopes.has('all');

  const tryDemo = async () => {
    if (demoBusy) return;
    setDemoBusy(true);
    try {
      const name = accounts.some((a) => a.name === 'Demo cloud') ? 'Demo cloud (sample)' : 'Demo cloud';
      await addCloud({ provider: 'demo', name, fields: {} });
    } catch (err) {
      toastError(err, 'Couldn’t add the demo cloud');
    } finally {
      setDemoBusy(false);
    }
  };

  const mountAll = () => {
    const existing = mounts.find((m) => m.scope === 'all');
    if (existing) {
      navigate({ view: 'mounts', accountId: null, path: '/' });
      pushToast('info', 'All clouds is already mounted', `Live at ${existing.location}`);
      return;
    }
    openModal({ type: 'mount', scope: 'all' });
  };

  return (
    <div className="files-view">
      <div className="files-head">
        <div className="files-head-text">
          <h1 className="page-title">All files</h1>
          <p className="page-sub">
            {accounts.length === 0
              ? 'Every cloud, one sky.'
              : `${pluralize(accounts.length, 'cloud')} connected · browse them separately or mount them as one drive`}
          </p>
        </div>
        <div className="files-head-tools">
          <button type="button" className="btn btn-secondary btn-sm" onClick={() => openModal({ type: 'addCloud' })}>
            <Plus size={15} /> Add cloud
          </button>
        </div>
      </div>
      <div className="files-scroll">
        {accounts.length === 0 ? (
          <EmptyState
            art="clouds"
            title="Your sky is clear"
            body="Connect a cloud account or add a local folder. SkyFiles keeps every file on demand and only downloads data when you open it — nothing is uploaded anywhere."
          >
            <button type="button" className="btn btn-primary" onClick={() => openModal({ type: 'addCloud' })}>
              <Plus size={15.5} /> Add your first cloud
            </button>
            <button type="button" className="btn btn-secondary" onClick={() => void tryDemo()} disabled={demoBusy}>
              {demoBusy ? <Loader2 size={15} className="spin" /> : <Sparkles size={15} />} Try the demo cloud
            </button>
          </EmptyState>
        ) : (
          <>
            <div className="section-row">
              <h2 className="section-title">Clouds</h2>
              <span className="section-meta">
                {pluralize(accounts.length, 'account')} · {mountedScopes.size > 0 ? `${mountedScopes.size} mounted` : 'none mounted yet'}
              </span>
            </div>
            <div className="cloud-cards">
              {accounts.map((acc) => {
                const spec = providerOf(acc.provider);
                const color = spec?.color ?? '#0EA5E9';
                const mounted = mountedScopes.has(acc.id);
                const active = loc.view === 'files' && loc.accountId === acc.id;
                return (
                  <button
                    key={acc.id}
                    type="button"
                    className={cx('cloud-card', active && 'is-active')}
                    style={{ ['--pc' as string]: color }}
                    onClick={() => goToAccount(acc.id)}
                  >
                    <div className="cloud-card-top">
                      <span className="cloud-card-glyph">
                        <ProviderGlyph provider={acc.provider} size={26} />
                      </span>
                      <span className="cloud-card-state">
                        {mounted ? (
                          <span className="pill pill--live">
                            <span className="pill-dot" /> Mounted
                          </span>
                        ) : (
                          <span className="pill pill--soft">On demand</span>
                        )}
                      </span>
                    </div>
                    <div className="cloud-card-body">
                      <span className="cloud-card-name">{acc.name}</span>
                      <span className="cloud-card-sub" title={accountHint(acc)}>
                        {spec?.name ?? acc.provider} · {accountHint(acc)}
                      </span>
                    </div>
                    <div className="cloud-card-foot">
                      <span className="cloud-card-path">/{acc.alias}</span>
                      <span className="cloud-card-open">
                        Open cloud <ArrowRight size={14} />
                      </span>
                    </div>
                  </button>
                );
              })}
              <button type="button" className="cloud-card cloud-card--add" onClick={() => openModal({ type: 'addCloud' })}>
                <span className="add-circle">
                  <Plus size={20} />
                </span>
                <span className="add-title">Add another cloud</span>
                <span className="add-sub">Drive, Dropbox, OneDrive, S3, WebDAV, NAS or local folder</span>
              </button>
            </div>

            <div className="root-hint">
              <span className="root-hint-icon">
                <Info size={17} />
              </span>
              <div className="root-hint-text">
                <strong>One folder per cloud, one drive when you want it.</strong>
                <p>
                  Each cloud lives under its own folder in the unified filesystem. Mount all clouds to browse them together as a single
                  drive — or mount one account on its own.
                </p>
              </div>
              <button type="button" className="btn btn-secondary btn-sm" onClick={mountAll}>
                {allMounted ? <Check size={15} /> : <HardDriveDownload size={15} />}
                {allMounted ? 'View mounts' : 'Mount all clouds'}
              </button>
            </div>
          </>
        )}
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Folder view                                                         */
/* ------------------------------------------------------------------ */

function FolderView() {
  const {
    loc,
    loading,
    orderedFiles,
    currentFolder,
    accounts,
    providers,
    viewMode,
    folderLockedBy,
    uploading,
    selectedFiles,
    selectFile,
    clearSelection,
    openModal,
    uploadToCurrent,
    pushToast,
    setInspectorOpen,
    setInspectorTab,
  } = useApp();
  const { inputRef, onPick, openPicker } = useUploadPicker();
  const [dragging, setDragging] = useState(false);
  const dragDepth = useRef(0);

  const account = accounts.find((a) => a.id === loc.accountId) ?? null;
  const spec = providers.find((p) => p.id === account?.provider);
  const lockedCount = orderedFiles.filter((f) => f.lock).length;
  const canWrite = Boolean(loc.accountId) && !folderLockedBy && !uploading;

  const title = loc.path === '/' ? account?.name ?? 'Cloud' : currentFolder?.name ?? loc.path.split('/').filter(Boolean).pop() ?? 'Folder';
  const summarySize = currentFolder?.preview?.summary?.includes('·')
    ? currentFolder.preview.summary.split('·').slice(1).join('·').trim()
    : '';
  const subtitle = loading
    ? 'Opening folder…'
    : loc.path === '/'
      ? `${pluralize(orderedFiles.length, 'item')} · ${spec?.name ?? account?.name ?? 'Cloud'}`
      : `${pluralize(orderedFiles.length, 'item')}${summarySize ? ` · ${summarySize}` : ''} · ${account?.name ?? ''}`;

  const writeBlockTitle = !loc.accountId
    ? 'Open a cloud first.'
    : folderLockedBy
      ? `Paused while “${folderLockedBy.name}” is open.`
      : '';

  useEffect(() => {
    setDragging(false);
    dragDepth.current = 0;
  }, [loc.accountId, loc.path]);

  const hasFiles = (e: DragEvent): boolean => Array.from(e.dataTransfer.types ?? []).includes('Files');

  const onDragEnter = (e: DragEvent) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    dragDepth.current += 1;
    setDragging(true);
  };
  const onDragOver = (e: DragEvent) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = canWrite ? 'copy' : 'none';
  };
  const onDragLeave = (e: DragEvent) => {
    if (!hasFiles(e)) return;
    dragDepth.current = Math.max(0, dragDepth.current - 1);
    if (dragDepth.current === 0) setDragging(false);
  };
  const onDrop = (e: DragEvent) => {
    e.preventDefault();
    dragDepth.current = 0;
    setDragging(false);
    const files = Array.from(e.dataTransfer.files ?? []);
    if (!files.length) return;
    if (!canWrite) {
      pushToast(
        folderLockedBy ? 'lock' : 'info',
        'Uploads are paused in this folder',
        folderLockedBy
          ? `“${folderLockedBy.name}” is open in another app. Close it or eject the drive before uploading.`
          : 'Open a cloud folder first.',
      );
      return;
    }
    void uploadToCurrent(files.map((f) => ({ name: f.name, size: f.size, type: f.type, rawFile: f })));
  };

  const onScrollClick = (e: MouseEvent) => {
    if (!(e.target as HTMLElement).closest('[data-file-item]')) clearSelection();
  };

  const viewLockedItem = () => {
    if (!folderLockedBy) return;
    selectFile(folderLockedBy);
    setInspectorOpen(true);
    setInspectorTab('details');
  };

  return (
    <div className="files-view">
      <div className="files-head">
        <div className="files-head-text">
          <div className="files-title-row">
            <h1 className="page-title" title={title}>
              {title}
            </h1>
            {spec && loc.path === '/' ? (
              <span className="provider-chip">
                <ProviderGlyph provider={spec.id} size={13} /> {spec.name}
              </span>
            ) : null}
          </div>
          <p className="page-sub">{subtitle}</p>
        </div>
        <div className="files-head-tools">
          <SortMenu />
        </div>
      </div>

      {folderLockedBy ? (
        <div className="folder-lock" role="status">
          <span className={cx('folder-lock-icon', folderLockedBy.lock?.mode === 'write' && 'is-write')}>
            <LockKeyhole size={16} />
          </span>
          <div className="folder-lock-text">
            <strong>
              {lockedCount === 1
                ? `“${folderLockedBy.name}” is ${folderLockedBy.lock?.mode === 'read' ? 'opened in a mounted drive — read only' : 'being edited in SkyFiles'}.`
                : `${lockedCount} items in this folder are open in other apps.`}
            </strong>
            <span>
              Editing, renaming, deleting and uploads are paused in this folder until {lockedCount === 1 ? 'it closes' : 'they close'}.
            </span>
          </div>
          <button type="button" className="btn btn-secondary btn-sm folder-lock-btn" onClick={viewLockedItem}>
            View item
          </button>
        </div>
      ) : null}

      {uploading ? (
        <div className="upload-strip" role="status">
          <Loader2 size={15} className="spin" />
          <span>Uploading to this folder…</span>
          <span className="upload-strip-bar">
            <span />
          </span>
        </div>
      ) : null}

      {selectedFiles.length > 0 ? <SelectionBar /> : null}

      <div
        className={cx('files-scroll', uploading && 'is-busy')}
        onClick={onScrollClick}
        onDragEnter={onDragEnter}
        onDragOver={onDragOver}
        onDragLeave={onDragLeave}
        onDrop={onDrop}
      >
        {loading ? (
          <FilesSkeleton viewMode={viewMode} />
        ) : orderedFiles.length === 0 ? (
          <EmptyState
            art="folder"
            title="This folder is empty"
            body={
              folderLockedBy
                ? `Uploads and new folders are paused while “${folderLockedBy.name}” is open in another app. Once it closes you can add files here.`
                : 'Drag files anywhere into this area, or upload them from your computer. Files stay on demand until you open them.'
            }
          >
            <button
              type="button"
              className="btn btn-primary"
              onClick={() => (canWrite ? openPicker() : pushToast('lock', 'Uploads are paused in this folder', writeBlockTitle))}
              aria-disabled={!canWrite}
              title={canWrite ? 'Upload files' : writeBlockTitle}
            >
              <Upload size={15} /> Upload files
            </button>
            <button
              type="button"
              className="btn btn-secondary"
              onClick={() => (canWrite ? openModal({ type: 'newFolder' }) : pushToast('lock', 'New folders are paused here', writeBlockTitle))}
              aria-disabled={!canWrite}
              title={canWrite ? 'Create a folder' : writeBlockTitle}
            >
              <FolderPlus size={15} /> New folder
            </button>
          </EmptyState>
        ) : viewMode === 'grid' ? (
          <FileGrid files={orderedFiles} />
        ) : (
          <FileList files={orderedFiles} />
        )}

        {dragging ? (
          <div className={cx('drop-overlay', !canWrite && 'is-blocked')} aria-hidden="true">
            <div className="drop-card">
              {canWrite ? <Upload size={22} /> : <LockKeyhole size={22} />}
              <strong>{canWrite ? 'Drop to upload' : 'Uploads are paused here'}</strong>
              <span>
                {canWrite
                  ? `Files will be added to “${title}”`
                  : folderLockedBy
                    ? `“${folderLockedBy.name}” is open in another app`
                    : 'Open a cloud folder first'}
              </span>
            </div>
          </div>
        ) : null}
      </div>

      <div className="files-foot">
        <span>
          {pluralize(orderedFiles.length, 'item')}
          {selectedFiles.length > 0 ? ` · ${selectedFiles.length} selected` : ''}
        </span>
        <span className="foot-note">
          <ShieldCheck size={12.5} /> On-demand hydration · 720p thumbnails stay on this device
        </span>
      </div>

      <input ref={inputRef} type="file" multiple hidden onChange={onPick} aria-hidden="true" tabIndex={-1} />
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Favorites view                                                      */
/* ------------------------------------------------------------------ */

export function FavoritesView() {
  const { favorites, loading, orderedFiles, viewMode, navigate, clearSelection } = useApp();

  return (
    <div className="files-view">
      <div className="files-head">
        <div className="files-head-text">
          <h1 className="page-title">Favorites</h1>
          <p className="page-sub">
            {loading
              ? 'Opening favorites…'
              : favorites.length === 0
                ? 'Starred files and folders from every cloud'
                : `${pluralize(favorites.length, 'starred item')} across your clouds`}
          </p>
        </div>
        {favorites.length > 0 && !loading ? (
          <div className="files-head-tools">
            <SortMenu />
          </div>
        ) : null}
      </div>
      <div
        className="files-scroll"
        onClick={(e) => {
          if (!(e.target as HTMLElement).closest('[data-file-item]')) clearSelection();
        }}
      >
        {loading ? (
          <FilesSkeleton viewMode={viewMode} cards={6} />
        ) : favorites.length === 0 ? (
          <EmptyState
            art="star"
            title="No favorites yet"
            body="Star the files and folders you come back to most — the star next to a folder, or right-click any item, adds it here."
          >
            <button type="button" className="btn btn-primary" onClick={() => navigate({ view: 'files', accountId: null, path: '/' })}>
              Browse files
            </button>
          </EmptyState>
        ) : viewMode === 'grid' ? (
          <FileGrid files={orderedFiles} />
        ) : (
          <FileList files={orderedFiles} />
        )}
      </div>
      <div className="files-foot">
        <span>{pluralize(favorites.length, 'item')}</span>
        <span className="foot-note">
          <Star size={12} /> Favorites are stored locally on this computer
        </span>
      </div>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Entry                                                               */
/* ------------------------------------------------------------------ */

export function FilesView() {
  const { searchActive, loc } = useApp();
  if (searchActive) return <SearchView />;
  if (loc.view === 'files' && !loc.accountId) return <AllFilesRoot />;
  return <FolderView />;
}
