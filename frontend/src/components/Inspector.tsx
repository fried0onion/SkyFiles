import type { ReactNode } from 'react';
import {
  CheckCircle2,
  Copy,
  Download,
  ExternalLink,
  FolderOpen,
  LockKeyhole,
  Maximize2,
  Pencil,
  Pin,
  Play,
  ShieldCheck,
  Sparkles,
  Star,
  X,
} from 'lucide-react';
import { unifiedPath, type RemoteFile } from '../api';
import { cx } from '../lib/cx';
import { formatBytes, formatDateTime, pluralize, relativeTime } from '../lib/format';
import { kindOf } from '../lib/fileKind';
import { useApp } from '../state/store';
import { FileGlyph } from './FileItems';
import { ProviderGlyph } from './ProviderGlyph';
import { Thumbnail } from './Thumbnail';
import { TransfersPanel } from './TransfersPanel';

/* ------------------------------------------------------------------ */
/* Single item: preview, actions, lock banner                          */
/* ------------------------------------------------------------------ */

function PreviewBlock({ file }: { file: RemoteFile }) {
  const { openLightbox } = useApp();
  // Fall back to kind-based art when the backend preview art is unset, so
  // images/videos/text remain clickable even if enrichment didn't run.
  const declared = file.preview?.art;
  const kindArt =
    file.kind === 'image'
      ? 'image'
      : file.kind === 'video'
        ? 'video'
        : file.kind === 'text'
          ? 'text'
          : file.kind === 'code'
            ? 'code'
            : null;
  const art = declared && declared !== 'none' ? declared : (kindArt ?? declared ?? 'none');
  const isImage = art === 'image';
  const isVideo = art === 'video';
  const duration = file.preview?.duration;

  const isText = art === 'text' || art === 'code';
  const note = file.isDir
    ? `Folder preview${file.preview?.summary ? ` · ${file.preview.summary}` : ''}`
    : isImage
      ? 'Local 720p thumbnail · click to open full screen'
      : isVideo
        ? `Poster frame${duration ? ` · ${duration}` : ''} · plays in the in-app player`
        : isText
          ? 'Click to open the file content'
          : 'Local 720p thumbnail · generated on this device only';

  if (isImage || isVideo || isText) {
    return (
      <>
        <button
          type="button"
          className={cx('insp-preview', 'insp-preview--interactive', isVideo && 'is-video')}
          onClick={() => openLightbox(file)}
          title={isVideo ? 'Play video in SkyFiles' : isText ? `Open ${file.name}` : 'Open full screen'}
          aria-label={isVideo ? `Play ${file.name}` : `Open ${file.name}`}
        >
          <Thumbnail file={file} />
          {isVideo ? (
            <span className="play-badge" aria-hidden="true">
              <Play size={20} fill="currentColor" strokeWidth={0} />
            </span>
          ) : (
            <span className="preview-chip">
              <Maximize2 size={11.5} /> {isText ? 'Open' : 'Full screen'}
            </span>
          )}
        </button>
        <p className="insp-preview-note">{note}</p>
      </>
    );
  }

  return (
    <>
      <div className={cx('insp-preview', file.isDir && 'is-folder')}>
        <Thumbnail file={file} />
      </div>
      <p className="insp-preview-note">{note}</p>
    </>
  );
}

function LockBanner({ file }: { file: RemoteFile }) {
  if (!file.lock) return null;
  const read = file.lock.mode === 'read';
  return (
    <div className={cx('lock-banner', read ? 'lock-banner--read' : 'lock-banner--write')} role="status">
      <span className="lock-banner-icon">{read ? <LockKeyhole size={15.5} /> : <Pencil size={14} />}</span>
      <div className="lock-banner-text">
        <strong>{file.lock.label}</strong>
        <p>
          {read
            ? 'A process using the mounted drive has this file open. Editing, renaming, deleting and uploads are paused in its folder until it closes or the drive is ejected.'
            : 'SkyFiles is holding edits for this file. You can keep editing here; renaming, deleting and uploads are paused in its folder, and other apps see a read-only copy.'}
        </p>
      </div>
    </div>
  );
}

function SingleDetails({ file }: { file: RemoteFile }) {
  const {
    openItem,
    openExternally,
    openLightbox,
    toggleFavorite,
    togglePin,
    downloadFile,
    copyText,
    settings,
  } = useApp();

  const art = file.preview?.art ?? 'none';
  const kind = kindOf(file);
  const readLocked = file.lock?.mode === 'read';
  const writeLocked = file.lock?.mode === 'write';
  const sizeText = file.isDir ? '—' : formatBytes(file.size);
  const cacheLabel = file.isDir
    ? file.preview?.summary ?? 'Folder'
    : file.pinned
      ? 'Available offline'
      : 'On demand';
  const cacheHint = file.isDir
    ? 'Folders load as you browse them'
    : file.pinned
      ? 'Pinned in the local cache on this device'
      : 'Stays in the cloud until you open or pin it';
  const thumbsOn = settings?.thumbnailsEnabled ?? true;

  const handleOpen = () => {
    if (file.isDir) {
      openItem(file);
    } else if (art === 'image' || art === 'video') {
      openLightbox(file);
    } else {
      void openExternally(file, 'open');
    }
  };

  const openLabel = file.isDir ? 'Open folder' : art === 'video' ? 'Play' : 'Open';
  const openTitle = file.isDir
    ? 'Open this folder in the file browser'
    : art === 'image'
      ? 'Open full screen'
      : art === 'video'
        ? 'Play in the in-app player'
        : 'Open in the default app (demo)';
  const editTitle = readLocked
    ? 'Read only while opened in a mounted drive. Editing is unavailable until it closes.'
    : writeLocked
      ? 'Continue editing in SkyFiles'
      : 'Edit in SkyFiles';

  return (
    <div className="insp-single">
      <PreviewBlock file={file} />

      <div className="insp-title-row">
        <div className="insp-title-text">
          <h2 className="insp-title" title={file.name}>
            {file.name}
          </h2>
          <p className="insp-subtitle">
            {file.isDir ? `Folder${file.preview?.summary ? ` · ${file.preview.summary}` : ''}` : `${kind} · ${sizeText}`}
          </p>
        </div>
        <button
          type="button"
          className={cx('icon-btn icon-btn--xs insp-star', file.favorite && 'is-starred')}
          onClick={() => void toggleFavorite(file)}
          title={file.favorite ? 'Remove from favorites' : 'Add to favorites'}
          aria-label={file.favorite ? 'Remove from favorites' : 'Add to favorites'}
          aria-pressed={Boolean(file.favorite)}
        >
          <Star size={16.5} fill={file.favorite ? 'currentColor' : 'none'} strokeWidth={1.9} />
        </button>
      </div>

      <LockBanner file={file} />

      <div className="insp-actions-primary">
        {file.isDir ? (
          <button type="button" className="btn btn-primary btn-block" onClick={handleOpen} title={openTitle}>
            <FolderOpen size={15.5} /> {openLabel}
          </button>
        ) : (
          <>
            <button type="button" className="btn btn-primary insp-open" onClick={handleOpen} title={openTitle}>
              {art === 'image' ? (
                <Maximize2 size={14.5} />
              ) : art === 'video' ? (
                <Play size={14.5} fill="currentColor" strokeWidth={0} />
              ) : (
                <ExternalLink size={15} />
              )}{' '}
              {openLabel}
            </button>
            <button
              type="button"
              className="btn btn-secondary insp-edit"
              disabled={readLocked}
              aria-disabled={readLocked}
              title={editTitle}
              onClick={() => (readLocked ? undefined : void openExternally(file, 'edit'))}
            >
              <Pencil size={14.5} /> {writeLocked ? 'Continue' : 'Edit'}
            </button>
          </>
        )}
      </div>

      <div className="insp-actions-grid">
        <button
          type="button"
          className="insp-action"
          disabled={file.isDir}
          title={file.isDir ? 'Folders can’t be downloaded directly' : 'Download a copy to your Downloads folder'}
          onClick={() => (file.isDir ? undefined : void downloadFile(file))}
        >
          <Download size={16} />
          <span>Download</span>
        </button>
        <button
          type="button"
          className={cx('insp-action', file.pinned && 'is-on')}
          disabled={file.isDir}
          aria-pressed={Boolean(file.pinned)}
          title={
            file.isDir
              ? 'Folders stay on demand — pin individual files'
              : file.pinned
                ? 'Remove the offline copy from this device'
                : 'Keep this file in the local cache for offline access'
          }
          onClick={() => (file.isDir ? undefined : void togglePin(file))}
        >
          {file.pinned ? <CheckCircle2 size={16} /> : <Pin size={16} />}
          <span>{file.pinned ? 'Pinned' : 'Pin offline'}</span>
        </button>
        <button type="button" className="insp-action" title="Copy full SkyFiles path" onClick={() => void copyText(unifiedPath(file), 'Path')}>
          <Copy size={16} />
          <span>Copy path</span>
        </button>
      </div>

      <dl className="meta-list">
        <div className="meta-row">
          <dt>Size</dt>
          <dd>{file.isDir ? file.preview?.summary ?? '—' : formatBytes(file.size)}</dd>
        </div>
        <div className="meta-row">
          <dt>Modified</dt>
          <dd title={formatDateTime(file.modifiedAt)}>
            {formatDateTime(file.modifiedAt)}
            <span className="meta-extra"> · {relativeTime(file.modifiedAt)}</span>
          </dd>
        </div>
        <div className="meta-row">
          <dt>Cloud</dt>
          <dd className="meta-cloud">
            <ProviderGlyph provider={file.provider} size={14} />
            <span>{file.accountName}</span>
          </dd>
        </div>
        <div className="meta-row">
          <dt>Kind</dt>
          <dd>{kind}</dd>
        </div>
        <div className="meta-row meta-row--stack">
          <dt>Path</dt>
          <dd>
            <button type="button" className="meta-path" onClick={() => void copyText(unifiedPath(file), 'Path')} title="Copy path">
              <code>{unifiedPath(file)}</code>
              <Copy size={12.5} />
            </button>
          </dd>
        </div>
        <div className="meta-row">
          <dt>Availability</dt>
          <dd>
            <span className={cx('avail', file.pinned && 'is-online')}>
              <span className="avail-dot" />
              {cacheLabel}
            </span>
            <div className="meta-hint">{cacheHint}</div>
          </dd>
        </div>
        {!file.isDir && art !== 'folder' ? (
          <div className="meta-row">
            <dt>Thumbnail</dt>
            <dd>
              {thumbsOn ? 'Local · 720p, never uploaded' : 'Thumbnails are turned off'}
            </dd>
          </div>
        ) : null}
      </dl>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Activity tab                                                        */
/* ------------------------------------------------------------------ */

const ACTION_LABEL: Record<string, string> = {
  opened: 'You opened this item',
  previewed: 'You previewed this item',
  edited: 'You edited this item',
  downloaded: 'You downloaded a copy',
  uploaded: 'You uploaded this item',
  created: 'You created this item',
};

function SingleActivity({ file }: { file: RemoteFile }) {
  const { recent, settings } = useApp();
  const key = `${file.accountId}:${file.path}`;
  const history = recent
    .filter((r) => r.file && `${r.file.accountId}:${r.file.path}` === key)
    .slice(0, 4);

  const events: { title: string; detail: string; icon: ReactNode; tone?: 'lock' | 'good' | 'plain' }[] = [];

  if (file.lock) {
    events.push({
      title: file.lock.mode === 'read' ? 'Opened in mounted drive — read only' : 'Editing in SkyFiles',
      detail: `${file.lock.owner ?? 'Another app'} · ${file.lock.since ? relativeTime(file.lock.since) : 'active now'}`,
      icon: <LockKeyhole size={13} />,
      tone: 'lock',
    });
  }
  for (const item of history) {
    events.push({
      title: ACTION_LABEL[item.entry.action] ?? `Activity: ${item.entry.action}`,
      detail: relativeTime(item.entry.at),
      icon: <Sparkles size={13} />,
    });
  }
  events.push({
    title: `Synced from ${file.accountName}`,
    detail: `${formatDateTime(file.modifiedAt)} · ${relativeTime(file.modifiedAt)}`,
    icon: <ProviderGlyph provider={file.provider} size={13} />,
  });
  if (!file.isDir) {
    events.push({
      title: (settings?.thumbnailsEnabled ?? true) ? '720p thumbnail generated locally' : 'Thumbnails are turned off',
      detail: (settings?.thumbnailsEnabled ?? true)
        ? 'One local-only preview, reused by the grid and inspector'
        : 'Turn them on in Settings → Storage & Cache',
      icon: <ShieldCheck size={13} />,
      tone: (settings?.thumbnailsEnabled ?? true) ? 'good' : 'plain',
    });
  } else {
    events.push({
      title: 'Folder listing indexed by SkyFiles Engine',
      detail: file.preview?.summary ?? 'On-demand folder',
      icon: <FolderOpen size={13} />,
    });
  }

  return (
    <div className="insp-activity">
      <p className="insp-activity-lead">
        Recent activity for <strong>{file.name}</strong>
      </p>
      <ol className="timeline">
        {events.map((ev, i) => (
          <li key={i} className={cx('timeline-item', ev.tone && `timeline-item--${ev.tone}`)}>
            <span className="timeline-node">{ev.icon}</span>
            <div className="timeline-body">
              <span className="timeline-title">{ev.title}</span>
              <span className="timeline-detail">{ev.detail}</span>
            </div>
          </li>
        ))}
      </ol>
      <p className="insp-activity-foot">Activity stays in this demo tab and is never uploaded.</p>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Multi selection                                                     */
/* ------------------------------------------------------------------ */

function MultiInspector({ files }: { files: RemoteFile[] }) {
  const {
    toggleFavoriteSelection,
    togglePinSelection,
    downloadSelection,
    copyPathSelection,
  } = useApp();
  const total = files.reduce((sum, f) => sum + (f.isDir ? 0 : f.size), 0);
  const clouds = new Set(files.map((f) => f.accountName)).size;
  const allFav = files.every((f) => f.favorite);
  const allDirs = files.every((f) => f.isDir);
  const allPinned = files.every((f) => f.pinned);

  return (
    <div className="insp-multi">
      <div className="multi-stack" aria-hidden="true">
        {files.slice(0, 3).map((f) => (
          <span className="multi-tile" key={`${f.accountId}:${f.path}`}>
            <Thumbnail file={f} />
          </span>
        ))}
      </div>
      <h2 className="insp-title">{pluralize(files.length, 'item')} selected</h2>
      <p className="insp-subtitle">
        {total > 0 ? formatBytes(total) : 'Folders only'} · from {pluralize(clouds, 'cloud')}
      </p>

      <div className="multi-list">
        {files.slice(0, 5).map((f) => (
          <div className="multi-row" key={`${f.accountId}:${f.path}`}>
            <FileGlyph file={f} size={24} />
            <span className="multi-row-name" title={f.name}>
              {f.name}
            </span>
            <span className="multi-row-cloud">{formatBytes(f.size)}</span>
          </div>
        ))}
        {files.length > 5 ? <div className="multi-more">+ {files.length - 5} more</div> : null}
      </div>

      <div className="insp-actions-primary">
        <button type="button" className="btn btn-primary btn-block" onClick={() => void downloadSelection()}>
          <Download size={15} /> Download all
        </button>
      </div>
      <div className="insp-actions-grid">
        <button type="button" className="insp-action" onClick={() => void toggleFavoriteSelection()} title={allFav ? 'Remove from favorites' : 'Add to favorites'}>
          <Star size={16} fill={allFav ? 'currentColor' : 'none'} />
          <span>{allFav ? 'Unfavorite' : 'Favorite'}</span>
        </button>
        <button
          type="button"
          className={cx('insp-action', allPinned && !allDirs && 'is-on')}
          disabled={allDirs}
          title={allDirs ? 'Folders stay on demand — pin individual files' : allPinned ? 'Remove offline copies' : 'Keep files offline'}
          onClick={() => void togglePinSelection()}
        >
          <Pin size={16} />
          <span>{allPinned ? 'Unpin' : 'Pin offline'}</span>
        </button>
        <button type="button" className="insp-action" onClick={() => void copyPathSelection()} title="Copy all paths">
          <Copy size={16} />
          <span>Copy paths</span>
        </button>
      </div>

      <p className="multi-hint">
        Right-click the selection to rename, mount or delete. Select a single item to see its full preview.
      </p>
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Empty state & shell                                                 */
/* ------------------------------------------------------------------ */

function InspectorEmpty() {
  return (
    <div className="insp-empty">
      <div className="insp-empty-art" aria-hidden="true">
        <Sparkles size={26} />
      </div>
      <h3>Nothing selected</h3>
      <p>Select a file or folder to see its preview, details and quick actions here.</p>
      <ul className="insp-tips">
        <li>
          <span className="tip-key">Double-click</span> opens a preview or enters a folder
        </li>
        <li>
          <span className="tip-key">Right-click</span> for pin, rename, mount and delete
        </li>
        <li>
          <span className="tip-key">Ctrl / ⌘ + click</span> selects several items
        </li>
      </ul>
    </div>
  );
}

export function Inspector() {
  const {
    inspectorOpen,
    inspectorTab,
    setInspectorTab,
    setInspectorOpen,
    selectedFiles,
    primaryFile,
    transferSummary,
  } = useApp();
  if (!inspectorOpen) return null;

  const count = selectedFiles.length;
  const activeTransfers = transferSummary?.activeCount ?? 0;

  return (
    <aside className="inspector" aria-label="Inspector">
      <header className="inspector-head">
        <div className="inspector-tabs" role="tablist" aria-label="Inspector sections">
          <button
            type="button"
            role="tab"
            aria-selected={inspectorTab === 'details'}
            className={cx('insp-tab', inspectorTab === 'details' && 'is-active')}
            onClick={() => setInspectorTab('details')}
          >
            Details
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={inspectorTab === 'activity'}
            className={cx('insp-tab', inspectorTab === 'activity' && 'is-active')}
            onClick={() => setInspectorTab('activity')}
          >
            Activity
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={inspectorTab === 'transfers'}
            className={cx('insp-tab', 'insp-tab--transfers', inspectorTab === 'transfers' && 'is-active')}
            onClick={() => setInspectorTab('transfers')}
          >
            Transfers
            {activeTransfers > 0 ? <span className="insp-tab-dot" aria-label={`${activeTransfers} active`} /> : null}
          </button>
        </div>
        <button
          type="button"
          className="icon-btn icon-btn--xs insp-close"
          onClick={() => setInspectorOpen(false)}
          title="Close inspector"
          aria-label="Close inspector"
        >
          <X size={15} />
        </button>
      </header>

      {inspectorTab === 'transfers' ? (
        <TransfersPanel />
      ) : (
        <div className="inspector-body">
          {count === 0 ? (
            <InspectorEmpty />
          ) : count > 1 ? (
            <MultiInspector files={selectedFiles} />
          ) : primaryFile ? (
            inspectorTab === 'details' ? (
              <SingleDetails file={primaryFile} />
            ) : (
              <SingleActivity file={primaryFile} />
            )
          ) : (
            <InspectorEmpty />
          )}
        </div>
      )}
    </aside>
  );
}
