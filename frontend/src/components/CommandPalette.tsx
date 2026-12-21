import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import {
  Clock3,
  CornerDownLeft,
  Files,
  HardDrive,
  HardDriveDownload,
  Layers,
  Loader2,
  Moon,
  Plus,
  Search,
  Settings2,
  Star,
  Sun,
} from 'lucide-react';
import { api, type RemoteFile } from '../api';
import { cx } from '../lib/cx';
import { formatBytes, pluralize } from '../lib/format';
import { useApp } from '../state/store';
import { FileGlyph } from './FileItems';
import { ProviderGlyph, providerLabel } from './ProviderGlyph';

interface PaletteItem {
  id: string;
  title: string;
  subtitle?: string;
  hint?: string;
  icon: ReactNode;
  keywords?: string;
  run(): void;
}

interface PaletteGroup {
  label: string;
  items: PaletteItem[];
  loading?: boolean;
}

export function CommandPalette() {
  const app = useApp();
  const {
    paletteOpen,
    setPaletteOpen,
    navigate,
    goToAccount,
    revealFile,
    openModal,
    toggleTheme,
    toggleTransparency,
    resolvedTheme,
    accounts,
    providers,
    favorites,
    mounts,
    transparencyOn,
  } = app;

  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const [fileHits, setFileHits] = useState<RemoteFile[]>([]);
  const [fileSearching, setFileSearching] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const closeRef = useRef(() => setPaletteOpen(false));
  closeRef.current = () => setPaletteOpen(false);

  useEffect(() => {
    if (!paletteOpen) return;
    setQuery('');
    setActive(0);
    setFileHits([]);
    const t = window.setTimeout(() => inputRef.current?.focus({ preventScroll: true }), 30);
    return () => window.clearTimeout(t);
  }, [paletteOpen, setPaletteOpen]);

  useEffect(() => {
    if (!paletteOpen) return;
    const q = query.trim();
    if (!q) {
      setFileHits([]);
      setFileSearching(false);
      return;
    }
    let alive = true;
    setFileSearching(true);
    const timer = window.setTimeout(async () => {
      try {
        const res = await api.searchFiles({ query: q, limit: 8 });
        if (!alive) return;
        setFileHits(res.slice(0, 8));
        setFileSearching(false);
      } catch {
        if (!alive) return;
        setFileHits([]);
        setFileSearching(false);
      }
    }, 140);
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [query, paletteOpen]);

  useEffect(() => {
    setActive(0);
  }, [query]);

  useEffect(() => {
    if (!paletteOpen) return;
    document.getElementById(`palette-item-${active}`)?.scrollIntoView({ block: 'nearest' });
  }, [active, paletteOpen, query, fileHits]);

  // Exit phase: keep rendering ~170ms after close begins so paletteOut
  // can play instead of the palette teleporting away.
  const [renderPalette, setRenderPalette] = useState(false);
  const [paletteClosing, setPaletteClosing] = useState(false);
  useEffect(() => {
    if (paletteOpen) {
      setRenderPalette(true);
      setPaletteClosing(false);
      return;
    }
    setPaletteClosing((was) => was || renderPalette);
    if (!renderPalette) return;
    const t = window.setTimeout(() => {
      setRenderPalette(false);
      setPaletteClosing(false);
    }, 175);
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [paletteOpen]);

  if (!renderPalette) return null;

  const q = query.trim().toLowerCase();
  const matches = (...texts: Array<string | undefined>): boolean =>
    !q || texts.some((t) => (t ?? '').toLowerCase().includes(q));

  const execute = (fn: () => void) => {
    setPaletteOpen(false);
    fn();
  };

  const glyph = (node: ReactNode, tone = 'plain'): ReactNode => <span className={cx('palette-glyph', `tone-${tone}`)}>{node}</span>;

  /* ---------------- quick actions ---------------- */
  const actions: PaletteItem[] = [
    {
      id: 'act-all',
      title: 'Go to All files',
      subtitle: 'Unified root with one folder per cloud',
      hint: 'Navigate',
      keywords: 'home browse clouds root',
      icon: glyph(<Files size={16} />, 'sky'),
      run: () => execute(() => navigate({ view: 'files', accountId: null, path: '/' })),
    },
    {
      id: 'act-fav',
      title: 'Go to Favorites',
      subtitle: 'Starred files and folders',
      hint: 'Navigate',
      keywords: 'starred bookmarks',
      icon: glyph(<Star size={16} />, 'amber'),
      run: () => execute(() => navigate({ view: 'favorites', accountId: null, path: '/' })),
    },
    {
      id: 'act-recent',
      title: 'Go to Recent',
      subtitle: 'Opened, edited and downloaded items',
      hint: 'Navigate',
      keywords: 'history activity',
      icon: glyph(<Clock3 size={16} />, 'slate'),
      run: () => execute(() => navigate({ view: 'recent', accountId: null, path: '/' })),
    },
    {
      id: 'act-mounts',
      title: 'Go to Mounts',
      subtitle: `${pluralize(mounts.length, 'active mount')}`,
      hint: 'Navigate',
      keywords: 'drives fuse webdav tray',
      icon: glyph(<HardDrive size={16} />, 'blue'),
      run: () => execute(() => navigate({ view: 'mounts', accountId: null, path: '/' })),
    },
    {
      id: 'act-settings',
      title: 'Go to Settings',
      subtitle: 'Appearance, cache, mounting, local data',
      hint: 'Navigate',
      keywords: 'preferences cache theme',
      icon: glyph(<Settings2 size={16} />, 'slate'),
      run: () => execute(() => navigate({ view: 'settings', accountId: null, path: '/' })),
    },
    {
      id: 'act-new-mount',
      title: 'New mount…',
      subtitle: 'Expose clouds as a FUSE drive or WebDAV share',
      hint: 'Action',
      keywords: 'mount fuse webdav drive create',
      icon: glyph(<HardDriveDownload size={16} />, 'blue'),
      run: () => execute(() => openModal({ type: 'mount' })),
    },
    {
      id: 'act-add-cloud',
      title: 'Add a cloud…',
      subtitle: 'Google Drive, Dropbox, OneDrive, S3, WebDAV, NAS, demo',
      hint: 'Action',
      keywords: 'connect account provider sign in oauth',
      icon: glyph(<Plus size={16} />, 'sky'),
      run: () => execute(() => openModal({ type: 'addCloud' })),
    },
    {
      id: 'act-theme',
      title: `Switch to ${resolvedTheme === 'dark' ? 'light' : 'dark'} theme`,
      subtitle: 'Toggle the appearance for every skin',
      hint: 'Action',
      keywords: 'theme dark light appearance toggle',
      icon: glyph(resolvedTheme === 'dark' ? <Sun size={16} /> : <Moon size={16} />, 'amber'),
      run: () => execute(() => void toggleTheme()),
    },
    {
      id: 'act-transparency',
      title: transparencyOn ? 'Turn off transparency effects' : 'Turn on transparency effects',
      subtitle: transparencyOn ? 'Use solid, higher-contrast surfaces' : 'Bring back glass chrome and blurred panels',
      hint: 'Action',
      keywords: 'glass solid blur transparency accessibility toggle',
      icon: glyph(<Layers size={16} />, 'teal'),
      run: () => execute(() => void toggleTransparency()),
    },
  ];

  const actionItems = actions.filter((a) => matches(a.title, a.subtitle, a.keywords));

  /* ---------------- clouds ---------------- */
  const mountedScopes = new Set(mounts.map((m) => m.scope));
  const cloudItems: PaletteItem[] = accounts
    .filter((acc) => matches(acc.name, providerLabel(acc.provider), acc.config?.account, acc.config?.bucket, 'cloud'))
    .map((acc) => {
      const spec = providers.find((p) => p.id === acc.provider);
      const mounted = mountedScopes.has(acc.id) || mountedScopes.has('all');
      return {
        id: `cloud-${acc.id}`,
        title: acc.name,
        subtitle: `${spec?.name ?? providerLabel(acc.provider)}${mounted ? ' · mounted' : ' · on demand'}`,
        hint: 'Cloud',
        icon: glyph(<ProviderGlyph provider={acc.provider} size={17} />),
        run: () => execute(() => goToAccount(acc.id)),
      };
    });

  /* ---------------- files & favorites ---------------- */
  const fileItems: PaletteItem[] = fileHits.map((file) => ({
    id: `file-${file.accountId}-${file.path}`,
    title: file.name,
    subtitle: `${file.accountName} · ${file.isDir ? 'Folder' : formatBytes(file.size)}`,
    hint: file.isDir ? 'Open' : 'Reveal',
    icon: <FileGlyph file={file} size={26} />,
    run: () =>
      execute(() => {
        if (file.isDir) navigate({ view: 'files', accountId: file.accountId, path: file.path });
        else revealFile(file);
      }),
  }));

  const favoriteItems: PaletteItem[] = q
    ? []
    : favorites.slice(0, 4).filter((f) => matches(f.name)).map((file) => ({
        id: `fav-${file.accountId}-${file.path}`,
        title: file.name,
        subtitle: `Favorite · ${file.accountName}`,
        hint: 'Reveal',
        icon: <FileGlyph file={file} size={26} />,
        run: () =>
          execute(() => {
            if (file.isDir) navigate({ view: 'files', accountId: file.accountId, path: file.path });
            else revealFile(file);
          }),
      }));

  const groups: PaletteGroup[] = [];
  if (actionItems.length) groups.push({ label: 'Quick actions', items: actionItems });
  if (cloudItems.length) groups.push({ label: 'Clouds', items: cloudItems });
  if (q) {
    if (favoriteItems.length) groups.push({ label: 'Favorites', items: favoriteItems });
    if (fileItems.length || fileSearching) {
      groups.push({ label: 'Files', items: fileItems, loading: fileSearching && fileItems.length === 0 });
    }
  } else if (favoriteItems.length) {
    groups.push({ label: 'Favorites', items: favoriteItems });
  }

  const flat = groups.flatMap((g) => g.items);
  const safeActive = flat.length ? Math.min(active, flat.length - 1) : -1;

  let runningIndex = 0;
  const indexedGroups = groups.map((g) => ({
    ...g,
    items: g.items.map((item) => ({ item, index: runningIndex++ })),
  }));

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (flat.length) setActive((safeActive + 1) % flat.length);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (flat.length) setActive((safeActive - 1 + flat.length) % flat.length);
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (safeActive >= 0) {
        const item = flat[safeActive];
        if (item) item.run();
      }
    } else if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      setPaletteOpen(false);
    }
  };

  return createPortal(
    <div
      className={cx('palette-overlay', paletteClosing && 'is-closing')}
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) setPaletteOpen(false);
      }}
    >
      <div className="palette" role="dialog" aria-modal="true" aria-label="Command palette">
        <div className="palette-input-row">
          <Search size={18} className="palette-search-icon" />
          <input
            ref={inputRef}
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={onKeyDown}
            placeholder="Search files, clouds, or type a command…"
            aria-label="Command palette search"
            autoComplete="off"
            spellCheck={false}
          />
          <kbd className="kbd">Esc</kbd>
        </div>

        <div className="palette-list" role="listbox" aria-label="Commands and results">
          {flat.length === 0 ? (
            <div className="palette-empty">
              {fileSearching ? (
                <>
                  <Loader2 size={18} className="spin" />
                  <span>Searching every cloud for “{query.trim()}”…</span>
                </>
              ) : (
                <>
                  <span className="palette-empty-art">
                    <Search size={20} />
                  </span>
                  <strong>No matches for “{query.trim()}”</strong>
                  <span>Try a file name, a cloud, or a command like “mount” or “theme”.</span>
                </>
              )}
            </div>
          ) : (
            indexedGroups.map((group) => (
              <div className="palette-group" key={group.label}>
                <div className="palette-group-label">
                  <span>{group.label}</span>
                  {group.label === 'Files' && fileSearching ? <Loader2 size={11} className="spin" /> : null}
                </div>
                {group.items.map(({ item, index }) => (
                  <button
                    key={item.id}
                    id={`palette-item-${index}`}
                    type="button"
                    role="option"
                    aria-selected={index === safeActive}
                    className={cx('palette-item', index === safeActive && 'is-active')}
                    onMouseMove={() => {
                      if (index !== safeActive) setActive(index);
                    }}
                    onClick={item.run}
                  >
                    <span className="palette-item-icon">{item.icon}</span>
                    <span className="palette-item-text">
                      <span className="palette-item-title">{item.title}</span>
                      {item.subtitle ? <span className="palette-item-sub">{item.subtitle}</span> : null}
                    </span>
                    {item.hint ? <span className="palette-item-hint">{item.hint}</span> : null}
                    {index === safeActive ? <CornerDownLeft size={13} className="palette-enter" /> : null}
                  </button>
                ))}
              </div>
            ))
          )}
        </div>

        <div className="palette-foot">
          <span className="palette-keys">
            <kbd className="kbd">↑</kbd>
            <kbd className="kbd">↓</kbd> Navigate
          </span>
          <span className="palette-keys">
            <kbd className="kbd">↵</kbd> Open
          </span>
          <span className="palette-keys">
            <kbd className="kbd">esc</kbd> Close
          </span>
          <span className="palette-brand">SkyFiles · Every cloud, one sky.</span>
        </div>
      </div>
    </div>,
    document.body,
  );
}
