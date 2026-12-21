import type { KeyboardEvent, MouseEvent } from 'react';
import { ArrowUpRight, Check, Download, Ellipsis, Lock, Pin, Star } from 'lucide-react';
import { fileKey, type RemoteFile, type ViewMode } from '../api';
import { cx } from '../lib/cx';
import { formatBytes, formatDateTime, relativeTime } from '../lib/format';
import { folderCountLabel, kindOf, kindVisual } from '../lib/fileKind';
import { useApp } from '../state/store';
import { ProviderGlyph } from './ProviderGlyph';
import { Thumbnail } from './Thumbnail';

/* ------------------------------------------------------------------ */
/* Small shared pieces                                                 */
/* ------------------------------------------------------------------ */

export function LockBadge({ file, short }: { file: RemoteFile; short?: boolean }) {
  if (!file.lock) return null;
  const read = file.lock.mode === 'read';
  return (
    <span
      className={cx('badge', 'badge-lock', read ? 'badge-lock--read' : 'badge-lock--write')}
      title={file.lock.label}
    >
      <Lock size={9.5} strokeWidth={2.5} />
      {short ? 'In use' : read ? 'Mounted drive' : 'Editing'}
    </span>
  );
}

export function PinBadge({ file }: { file: RemoteFile }) {
  if (!file.pinned) return null;
  return (
    <span className="badge badge-pin" title="Pinned offline — kept in the local cache on this device">
      <Pin size={9.5} strokeWidth={2.4} />
      Offline
    </span>
  );
}

export function FileGlyph({ file, size = 30 }: { file: RemoteFile; size?: number }) {
  const visual = kindVisual(file);
  const Icon = visual.icon;
  return (
    <span
      className={cx('file-glyph', `tone-${visual.tone}`)}
      style={{ width: size, height: size, borderRadius: Math.round(size * 0.3) }}
      aria-hidden="true"
    >
      <Icon
        size={Math.round(size * 0.53)}
        strokeWidth={1.9}
        fill={visual.fill ? 'currentColor' : 'none'}
        fillOpacity={visual.fill ? 0.18 : undefined}
      />
    </span>
  );
}

const stop = (e: MouseEvent): void => {
  e.stopPropagation();
};

/* ------------------------------------------------------------------ */
/* Grid card                                                           */
/* ------------------------------------------------------------------ */

export function FileCard({ file }: { file: RemoteFile }) {
  const { selectedKeys, selectMode, exitingKeys, selectFile, openItem, openContextMenu, downloadFile, togglePin } = useApp();
  const key = fileKey(file);
  const selected = selectedKeys.includes(key);
  const meta = file.isDir ? folderCountLabel(file) : formatBytes(file.size);
  const isVideo = file.preview?.art === 'video';

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      if (selectMode) selectFile(file, { toggle: true });
      else openItem(file);
    }
  };

  return (
    <div
      role="button"
      tabIndex={0}
      aria-selected={selected}
      aria-label={`${file.name}, ${meta}, in ${file.accountName}`}
      className={cx('file-card', selected && 'is-selected', exitingKeys.includes(key) && 'is-exiting')}
      data-file-item
      data-file-key={key}
      onClick={(e) => selectFile(file, { toggle: e.metaKey || e.ctrlKey })}
      onDoubleClick={() => {
        if (!selectMode) openItem(file);
      }}
      onContextMenu={(e) => {
        e.preventDefault();
        e.stopPropagation();
        openContextMenu(file, e.clientX, e.clientY);
      }}
      onKeyDown={onKeyDown}
    >
      <div className="file-thumb-wrap">
        <Thumbnail file={file} />
        {selectMode ? (
          <span className={cx('select-check', selected && 'is-checked')} aria-hidden="true">
            {selected ? <Check size={12} strokeWidth={3.2} /> : null}
          </span>
        ) : selected ? (
          <span className="select-mark" aria-hidden="true">
            <Check size={11} strokeWidth={3.2} />
          </span>
        ) : null}
        {isVideo && file.preview?.duration ? <span className="thumb-duration">{file.preview.duration}</span> : null}
        {file.lock || file.pinned ? (
          <div className="file-badges">
            <LockBadge file={file} short />
            <PinBadge file={file} />
          </div>
        ) : null}
        {!selectMode ? (
        <div className="card-quick" onClick={stop} onDoubleClick={stop}>
          {file.isDir ? (
            <button
              type="button"
              className="quick-btn"
              title="Open folder"
              aria-label="Open folder"
              onClick={(e) => {
                stop(e);
                openItem(file);
              }}
            >
              <ArrowUpRight size={14.5} />
            </button>
          ) : (
            <button
              type="button"
              className="quick-btn"
              title="Download"
              aria-label="Download"
              onClick={(e) => {
                stop(e);
                void downloadFile(file);
              }}
            >
              <Download size={14} />
            </button>
          )}
          {!file.isDir ? (
            <button
              type="button"
              className={cx('quick-btn', file.pinned && 'is-on')}
              title={file.pinned ? 'Remove offline copy' : 'Pin offline'}
              aria-label={file.pinned ? 'Remove offline copy' : 'Pin offline'}
              onClick={(e) => {
                stop(e);
                void togglePin(file);
              }}
            >
              <Pin size={14} />
            </button>
          ) : null}
          <button
            type="button"
            className="quick-btn"
            title="More actions"
            aria-label="More actions"
            onClick={(e) => {
              stop(e);
              const r = e.currentTarget.getBoundingClientRect();
              openContextMenu(file, r.right - 8, r.bottom + 6);
            }}
          >
            <Ellipsis size={15} />
          </button>
        </div>
        ) : null}
      </div>
      <div className="file-card-info">
        <div className="file-name-row">
          <span className="file-name" title={file.name}>
            {file.name}
          </span>
          {file.favorite ? (
            <Star size={12} className="fav-mark" fill="currentColor" strokeWidth={1.4} aria-label="Favorite" />
          ) : null}
        </div>
        <div className="file-meta">
          <ProviderGlyph provider={file.provider} size={12} />
          <span className="file-meta-cloud">{file.accountName}</span>
          <span className="dot-sep">·</span>
          <span>{meta}</span>
        </div>
      </div>
    </div>
  );
}

export function FileGrid({ files }: { files: RemoteFile[] }) {
  return (
    <div className="file-grid" aria-label="Files">
      {files.map((file) => (
        <FileCard key={fileKey(file)} file={file} />
      ))}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* List rows                                                           */
/* ------------------------------------------------------------------ */

function FileListRow({ file }: { file: RemoteFile }) {
  const { selectedKeys, selectMode, exitingKeys, selectFile, openItem, openContextMenu } = useApp();
  const key = fileKey(file);
  const selected = selectedKeys.includes(key);

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      if (selectMode) selectFile(file, { toggle: true });
      else openItem(file);
    }
  };

  return (
    <div
      role="row"
      tabIndex={0}
      aria-selected={selected}
      className={cx('file-row', 'file-row--item', selected && 'is-selected', exitingKeys.includes(key) && 'is-exiting')}
      data-file-item
      data-file-key={key}
      onClick={(e) => selectFile(file, { toggle: e.metaKey || e.ctrlKey })}
      onDoubleClick={() => {
        if (!selectMode) openItem(file);
      }}
      onContextMenu={(e) => {
        e.preventDefault();
        e.stopPropagation();
        openContextMenu(file, e.clientX, e.clientY);
      }}
      onKeyDown={onKeyDown}
    >
      <div className="col-name" role="cell">
        {selectMode ? (
          <span className={cx('select-check select-check--row', selected && 'is-checked')} aria-hidden="true">
            {selected ? <Check size={12} strokeWidth={3.2} /> : null}
          </span>
        ) : null}
        <FileGlyph file={file} size={30} />
        <span className="row-name" title={file.name}>
          {file.name}
        </span>
        <span className="row-badges">
          {file.lock ? <LockBadge file={file} /> : null}
          {file.pinned ? <PinBadge file={file} /> : null}
          {file.favorite ? (
            <Star size={12} className="fav-mark" fill="currentColor" strokeWidth={1.4} aria-label="Favorite" />
          ) : null}
        </span>
      </div>
      <span className="col-size" role="cell">
        {file.isDir ? '—' : formatBytes(file.size)}
      </span>
      <span className="col-modified" role="cell" title={formatDateTime(file.modifiedAt)}>
        {relativeTime(file.modifiedAt)}
      </span>
      <span className="col-cloud" role="cell" title={`${file.accountName} · ${kindOf(file)}`}>
        <ProviderGlyph provider={file.provider} size={14} />
        <span className="row-cloud-name">{file.accountName}</span>
      </span>
      <span className="col-actions" role="cell">
        <button
          type="button"
          className="icon-btn icon-btn--xs row-more"
          title="More actions"
          aria-label={`More actions for ${file.name}`}
          onClick={(e) => {
            e.stopPropagation();
            const r = e.currentTarget.getBoundingClientRect();
            openContextMenu(file, r.right - 8, r.bottom + 6);
          }}
        >
          <Ellipsis size={15} />
        </button>
      </span>
    </div>
  );
}

export function FileList({ files }: { files: RemoteFile[] }) {
  return (
    <div className="file-list" role="table" aria-label="Files">
      <div className="file-row file-list-head" role="row">
        <span className="col-name" role="columnheader">
          Name
        </span>
        <span className="col-size" role="columnheader">
          Size
        </span>
        <span className="col-modified" role="columnheader">
          Modified
        </span>
        <span className="col-cloud" role="columnheader">
          Cloud
        </span>
        <span className="col-actions" role="columnheader">
          <span className="sr-only">Actions</span>
        </span>
      </div>
      {files.map((file) => (
        <FileListRow key={fileKey(file)} file={file} />
      ))}
    </div>
  );
}

/* ------------------------------------------------------------------ */
/* Loading skeletons                                                   */
/* ------------------------------------------------------------------ */

export function FilesSkeleton({ viewMode, cards = 8 }: { viewMode: ViewMode; cards?: number }) {
  if (viewMode === 'list') {
    return (
      <div className="skeleton-list" aria-hidden="true">
        {Array.from({ length: 7 }).map((_, i) => (
          <div className="skeleton-row" key={i}>
            <span className="sk sk-glyph" />
            <span className="sk sk-line" style={{ width: `${26 + ((i * 13) % 22)}%` }} />
            <span className="sk sk-line sk-sm" style={{ marginLeft: 'auto', width: 54 }} />
            <span className="sk sk-line sk-sm" style={{ width: 72 }} />
            <span className="sk sk-line sk-sm" style={{ width: 84 }} />
          </div>
        ))}
      </div>
    );
  }
  return (
    <div className="file-grid skeleton-grid" aria-hidden="true">
      {Array.from({ length: cards }).map((_, i) => (
        <div className="skeleton-card" key={i}>
          <div className="sk sk-thumb" />
          <span className="sk sk-line" style={{ width: `${52 + ((i * 11) % 28)}%` }} />
          <span className="sk sk-line sk-sm" style={{ width: `${34 + ((i * 7) % 18)}%` }} />
        </div>
      ))}
    </div>
  );
}

export function RowsSkeleton({ rows = 6 }: { rows?: number }) {
  return (
    <div className="skeleton-list" aria-hidden="true">
      {Array.from({ length: rows }).map((_, i) => (
        <div className="skeleton-row skeleton-row--recent" key={i}>
          <span className="sk sk-glyph" />
          <div className="skeleton-recent-text">
            <span className="sk sk-line" style={{ width: `${32 + ((i * 17) % 30)}%` }} />
            <span className="sk sk-line sk-sm" style={{ width: `${22 + ((i * 9) % 18)}%` }} />
          </div>
          <span className="sk sk-line sk-sm" style={{ width: 64 }} />
        </div>
      ))}
    </div>
  );
}
