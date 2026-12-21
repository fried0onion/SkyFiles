import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import {
  Copy,
  Download,
  ExternalLink,
  Eye,
  FolderOpen,
  Maximize2,
  Pencil,
  Pin,
  Play,
  PinOff,
  Star,
  Trash2,
} from 'lucide-react';
import { unifiedPath } from '../api';
import { cx } from '../lib/cx';
import { useApp, type ContextMenuState } from '../state/store';

interface MenuEntry {
  key: string;
  label: string;
  icon: ReactNode;
  hint?: string;
  title?: string;
  onClick?: () => void;
  disabled?: boolean;
  danger?: boolean;
  separatorBefore?: boolean;
}

export function ContextMenu() {
  const {
    contextMenu,
    selectedFiles,
    loc,
    folderLockedBy,
    searchActive,
    closeContextMenu,
    openItem,
    openExternally,
    openLightbox,
    revealFile,
    downloadSelection,
    togglePinSelection,
    toggleFavorite,
    toggleFavoriteSelection,
    copyPathSelection,
    openModal,
    setInspectorOpen,
    setInspectorTab,
    primaryFile,
  } = useApp();
  const menuRef = useRef<HTMLDivElement>(null);
  const closeRef = useRef(closeContextMenu);
  closeRef.current = closeContextMenu;
  const [pos, setPos] = useState<{ left: number; top: number; ox: number; oy: number } | null>(null);
  // Exit phase: keep the last menu mounted ~160ms after the store clears
  // it so menuOut can play (origin-aware close back toward the cursor).
  const [lastMenu, setLastMenu] = useState<ContextMenuState | null>(null);
  const [closing, setClosing] = useState(false);
  useEffect(() => {
    if (contextMenu) {
      setLastMenu(contextMenu);
      setClosing(false);
      return;
    }
    if (!lastMenu) return;
    setClosing(true);
    const t = window.setTimeout(() => {
      setLastMenu(null);
      setClosing(false);
      setPos(null);
    }, 170);
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [contextMenu]);

  useEffect(() => {
    if (!contextMenu) return;
    const onResize = () => closeRef.current();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') closeRef.current();
    };
    window.addEventListener('resize', onResize);
    window.addEventListener('blur', onResize);
    document.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('resize', onResize);
      window.removeEventListener('blur', onResize);
      document.removeEventListener('keydown', onKey);
    };
  }, [contextMenu]);

  useLayoutEffect(() => {
    if (!contextMenu) {
      return; // closing: keep last measured pos while exit animation runs
    }
    const el = menuRef.current;
    if (!el) return;
    const w = el.offsetWidth || 250;
    const h = el.offsetHeight || 320;
    const margin = 10;
    let left = Math.min(contextMenu.x, window.innerWidth - w - margin);
    left = Math.max(margin, left);
    let top = contextMenu.y;
    if (top + h + margin > window.innerHeight) top = contextMenu.y - h - 12;
    top = Math.max(margin, Math.min(top, window.innerHeight - h - margin));
    // Origin = cursor point relative to the final menu box, so the menu
    // scales out of / back into the exact spot that was right-clicked.
    const ox = Math.min(100, Math.max(0, ((contextMenu.x - left) / w) * 100));
    const oy = Math.min(100, Math.max(0, ((contextMenu.y - top) / h) * 100));
    setPos({ left, top, ox, oy });
  }, [contextMenu, selectedFiles.length, searchActive, loc.view, folderLockedBy]);

  const renderMenu = contextMenu ?? lastMenu;
  if (!renderMenu) return null;

  const count = selectedFiles.length;
  const single = count === 1 ? selectedFiles[0] : null;
  const anyLocked = selectedFiles.some((f) => f.lock);
  const allDirs = selectedFiles.every((f) => f.isDir);
  const allPinned = selectedFiles.every((f) => f.pinned);
  const allFav = selectedFiles.every((f) => f.favorite);
  const inFavoritesOrSearch = searchActive || loc.view === 'favorites';
  const folderBlocks = loc.view === 'files' && !searchActive && Boolean(folderLockedBy);

  const lockedNames = selectedFiles
    .filter((f) => f.lock)
    .map((f) => `“${f.name}”`)
    .join(', ');
  const deleteBlocked = anyLocked
    ? `${lockedNames} ${count === 1 ? 'is' : 'are'} open in another app.`
    : folderBlocks
      ? `Deleting is paused while “${folderLockedBy?.name}” is open in another app.`
      : '';

  const favTarget = !allFav;
  const pinTarget = !allPinned;

  const entries: MenuEntry[] = [];

  if (single) {
    if (single.isDir) {
      entries.push({
        key: 'open',
        label: 'Open folder',
        icon: <FolderOpen size={14.5} />,
        onClick: () => openItem(single),
      });
    } else if (single.preview?.art === 'image') {
      entries.push({
        key: 'open',
        label: 'Open full screen',
        icon: <Maximize2 size={14} />,
        onClick: () => openLightbox(single),
      });
    } else if (single.preview?.art === 'video') {
      entries.push({
        key: 'open',
        label: 'Play in SkyFiles',
        icon: <Play size={14} fill="currentColor" strokeWidth={0} />,
        onClick: () => openLightbox(single),
      });
    } else {
      entries.push({
        key: 'open',
        label: 'Open',
        icon: <ExternalLink size={14.5} />,
        onClick: () => void openExternally(single, 'open'),
      });
    }
    if (!single.isDir) {
      entries.push({
        key: 'preview',
        label: 'Preview in inspector',
        icon: <Eye size={14.5} />,
        onClick: () => {
          setInspectorTab('details');
          setInspectorOpen(true);
        },
      });
    }
    if (inFavoritesOrSearch) {
      entries.push({
        key: 'reveal',
        label: 'Show in folder',
        icon: <FolderOpen size={14.5} />,
        onClick: () => revealFile(single),
      });
    }
  }

  entries.push({
    key: 'download',
    label: count > 1 ? `Download ${count} items` : 'Download',
    icon: <Download size={14.5} />,
    disabled: allDirs,
    title: allDirs ? 'Folders can’t be downloaded directly' : 'Download to your Downloads folder',
    separatorBefore: entries.length > 0,
    onClick: () => void downloadSelection(),
  });
  entries.push({
    key: 'pin',
    label: pinTarget ? (count > 1 ? 'Pin all offline' : 'Pin offline') : count > 1 ? 'Remove all offline copies' : 'Remove offline',
    icon: pinTarget ? <Pin size={14.5} /> : <PinOff size={14.5} />,
    disabled: allDirs,
    title: allDirs ? 'Folders stay on demand — pin individual files' : pinTarget ? 'Keep on this device for offline access' : 'Remove the offline copy from this device',
    onClick: () => void togglePinSelection(),
  });
  entries.push({
    key: 'fav',
    label: favTarget ? 'Add to favorites' : 'Remove from favorites',
    icon: <Star size={14.5} fill={!favTarget ? 'currentColor' : 'none'} />,
    onClick: () => {
      if (single) void toggleFavorite(single);
      else void toggleFavoriteSelection();
    },
  });
  entries.push({
    key: 'rename',
    label: 'Rename…',
    icon: <Pencil size={14.5} />,
    disabled: count !== 1 || anyLocked,
    title:
      count !== 1
        ? 'Select a single item to rename it'
        : anyLocked
          ? 'Locked items can’t be renamed while they are open'
          : 'Rename…',
    separatorBefore: true,
    onClick: () => {
      if (single) openModal({ type: 'rename', file: single });
    },
  });
  entries.push({
    key: 'copy',
    label: count > 1 ? `Copy ${count} paths` : 'Copy path',
    icon: <Copy size={14.5} />,
    hint: count === 1 && primaryFile ? shorten(unifiedPath(primaryFile)) : undefined,
    onClick: () => void copyPathSelection(),
  });
  entries.push({
    key: 'delete',
    label: count > 1 ? `Delete ${count} items…` : 'Delete…',
    icon: <Trash2 size={14.5} />,
    danger: true,
    separatorBefore: true,
    disabled: Boolean(deleteBlocked),
    title: deleteBlocked || 'Delete from the cloud…',
    onClick: () => openModal({ type: 'delete', files: selectedFiles }),
  });

  const cloudCount = new Set(selectedFiles.map((f) => f.accountName)).size;

  return (
    <>
      <div
        className="ctx-backdrop"
        onMouseDown={closeContextMenu}
        onContextMenu={(e) => {
          e.preventDefault();
          closeContextMenu();
        }}
      />
      <div
        className={cx('ctx-menu menu', closing && 'is-closing')}
        role="menu"
        aria-label={`Actions for ${single ? single.name : `${count} items`}`}
        aria-hidden={closing || undefined}
        ref={menuRef}
        style={{
          left: pos?.left ?? renderMenu.x,
          top: pos?.top ?? renderMenu.y,
          visibility: pos ? 'visible' : 'hidden',
          transformOrigin: pos ? `${pos.ox}% ${pos.oy}%` : undefined,
        }}
        onContextMenu={(e) => e.preventDefault()}
      >
        <div className="ctx-head">
          <strong title={single ? single.name : undefined}>{single ? single.name : `${count} items selected`}</strong>
          <span>
            {single
              ? `${single.accountName}${single.lock ? ` · ${single.lock.label}` : ''}`
              : `${count} items across ${cloudCount} cloud${cloudCount === 1 ? '' : 's'}`}
          </span>
        </div>
        {entries.map((entry) => (
          <div key={entry.key}>
            {entry.separatorBefore ? <div className="menu-sep" role="separator" /> : null}
            <button
              type="button"
              role="menuitem"
              className={cx('menu-item ctx-item', entry.danger && 'is-danger', entry.disabled && 'is-disabled')}
              disabled={entry.disabled}
              title={entry.title}
              onClick={() => {
                if (entry.disabled) return;
                const fn = entry.onClick;
                closeContextMenu();
                fn?.();
              }}
            >
              <span className="menu-item-icon ctx-icon">{entry.icon}</span>
              <span className="menu-item-label">{entry.label}</span>
              {entry.hint ? <span className="menu-item-hint ctx-hint">{entry.hint}</span> : null}
            </button>
          </div>
        ))}
      </div>
    </>
  );
}

function shorten(text: string): string {
  if (text.length <= 22) return text;
  return `…${text.slice(text.length - 21)}`;
}


