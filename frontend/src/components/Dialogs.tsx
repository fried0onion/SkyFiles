import { useEffect, useRef, useState, type FormEvent } from 'react';
import { createPortal } from 'react-dom';
import {
  AlertTriangle,
  Check,
  Copy,
  Download,
  FolderPlus,
  HardDriveDownload,
  Info,
  Loader2,
  LockKeyhole,
  Pencil,
  Trash2,
  Unplug,
  X,
} from 'lucide-react';
import { api, unifiedPath, type RemoteFile } from '../api';
import { cx } from '../lib/cx';
import { kindOf } from '../lib/fileKind';
import { errorMessage, useApp } from '../state/store';
import { FileGlyph } from './FileItems';
import { Modal } from './Modal';
import { ProviderGlyph } from './ProviderGlyph';
import { Thumbnail } from './Thumbnail';
import { VideoPlayer } from './VideoPlayer';

/* ------------------------------------------------------------------ */
/* New folder                                                          */
/* ------------------------------------------------------------------ */

export function NewFolderDialog() {
  const { modal, folderLockedBy, createFolderInCurrent, closeModal } = useApp();
  const [name, setName] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  if (modal?.type !== 'newFolder') return null;

  const blocked = Boolean(folderLockedBy);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    if (!name.trim()) {
      setError('Enter a name for the new folder.');
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await createFolderInCurrent(name.trim());
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <Modal onClose={() => !busy && closeModal()} size="sm" labelledBy="newfolder-title" closeOnOverlay={!busy}>
      <form onSubmit={submit} noValidate>
        <div className="modal-head modal-head--compact">
          <div className="dialog-title-row">
            <span className="dialog-icon">
              <FolderPlus size={17} />
            </span>
            <div>
              <h2 id="newfolder-title">New folder</h2>
                </div>
          </div>
          <button type="button" className="icon-btn modal-close" onClick={closeModal} aria-label="Close" disabled={busy}>
            <X size={17} />
          </button>
        </div>
        <div className="modal-body modal-body--compact">
          {blocked ? (
            <div className="inline-alert inline-alert--lock" role="alert">
              <LockKeyhole size={15} />
              <span>
                <strong>“{folderLockedBy?.name}” is open in another app.</strong> New folders are paused in this folder until it closes.
              </span>
            </div>
          ) : null}
          <div className={cx('field', error && 'has-error')}>
            <label htmlFor="newfolder-name">Folder name</label>
            <div className="input-wrap">
              <input
                id="newfolder-name"
                data-autofocus
                type="text"
                value={name}
                placeholder="e.g. Q1 Planning"
                onChange={(e) => {
                  setName(e.target.value);
                  if (error) setError(null);
                }}
                autoComplete="off"
                spellCheck={false}
                disabled={blocked || busy}
                aria-invalid={Boolean(error)}
              />
            </div>
            {error ? <p className="field-error">{error}</p> : null}
          </div>
        </div>
        <div className="modal-foot modal-foot--compact">
          <button type="button" className="btn btn-ghost" onClick={closeModal} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" data-busy={busy || undefined} disabled={busy || blocked}>
            {busy ? <Loader2 size={15} className="spin" /> : <FolderPlus size={15} />}
            {busy ? 'Creating…' : 'Create folder'}
          </button>
        </div>
      </form>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Rename                                                              */
/* ------------------------------------------------------------------ */

export function RenameDialog() {
  const { modal, renameFile, closeModal } = useApp();
  const file = modal?.type === 'rename' ? modal.file : null;
  const [name, setName] = useState(file?.name ?? '');
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!file) return;
    const t = window.setTimeout(() => {
      const input = inputRef.current;
      if (!input) return;
      input.focus({ preventScroll: true });
      const dot = file.name.lastIndexOf('.');
      if (!file.isDir && dot > 0) input.setSelectionRange(0, dot);
      else input.select();
    }, 90);
    return () => window.clearTimeout(t);
  }, [file]);

  if (modal?.type !== 'rename' || !file) return null;

  const locked = Boolean(file.lock);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || locked) return;
    if (!name.trim()) {
      setError('Enter a new name.');
      return;
    }
    if (name.trim() === file.name) {
      closeModal();
      return;
    }
    setBusy(true);
    setError(null);
    try {
      await renameFile(file, name.trim());
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <Modal onClose={() => !busy && closeModal()} size="sm" labelledBy="rename-title" closeOnOverlay={!busy}>
      <form onSubmit={submit} noValidate>
        <div className="modal-head modal-head--compact">
          <div className="dialog-title-row">
            <span className="dialog-icon">
              <Pencil size={16} />
            </span>
            <div>
              <h2 id="rename-title">Rename {file.isDir ? 'folder' : 'file'}</h2>
              <p className="modal-sub">
                in {file.accountName} · {file.isDir ? 'Folder' : kindOf(file)}
              </p>
            </div>
          </div>
          <button type="button" className="icon-btn modal-close" onClick={closeModal} aria-label="Close" disabled={busy}>
            <X size={17} />
          </button>
        </div>
        <div className="modal-body modal-body--compact">
          <div className="rename-current">
            <FileGlyph file={file} size={30} />
            <div className="rename-current-text">
              <span className="rename-current-label">Current name</span>
              <span className="rename-current-name" title={file.name}>
                {file.name}
              </span>
            </div>
          </div>
          {locked ? (
            <div className="inline-alert inline-alert--lock" role="alert">
              <LockKeyhole size={15} />
              <span>
                <strong>{file.lock?.label}.</strong>{' '}
                {file.lock?.mode === 'read'
                  ? 'Close the app using the mounted drive (or eject the mount) before renaming this file.'
                  : 'Finish editing in SkyFiles before renaming this file.'}
              </span>
            </div>
          ) : null}
          <div className={cx('field', error && 'has-error')}>
            <label htmlFor="rename-name">New name</label>
            <div className="input-wrap">
              <input
                id="rename-name"
                ref={inputRef}
                type="text"
                value={name}
                onChange={(e) => {
                  setName(e.target.value);
                  if (error) setError(null);
                }}
                autoComplete="off"
                spellCheck={false}
                disabled={busy || locked}
                aria-invalid={Boolean(error)}
              />
            </div>
            {error ? <p className="field-error">{error}</p> : null}
          </div>
        </div>
        <div className="modal-foot modal-foot--compact">
          <button type="button" className="btn btn-ghost" onClick={closeModal} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" data-busy={busy || undefined} disabled={busy || locked}>
            {busy ? <Loader2 size={15} className="spin" /> : <Check size={15} />}
            {busy ? 'Renaming…' : 'Rename'}
          </button>
        </div>
      </form>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Delete                                                              */
/* ------------------------------------------------------------------ */

export function DeleteDialog() {
  const { modal, deleteFiles, closeModal } = useApp();
  const targets = modal?.type === 'delete' ? modal.files : [];
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  if (modal?.type !== 'delete') return null;

  const single = targets.length === 1 ? targets[0] : null;
  const locked = targets.filter((f) => f.lock);
  const anyDir = targets.some((f) => f.isDir);
  const title = single ? `Delete “${single.name}”?` : `Delete ${targets.length} items?`;
  const clouds = Array.from(new Set(targets.map((f) => f.accountName)));
  const body = single
    ? `${single.isDir ? 'This folder' : 'This item'} will be removed from ${single.accountName}. This deletes it in the cloud, not just from this device.`
    : `${targets.length} items will be removed from ${clouds.length === 1 ? clouds[0] : `${clouds.length} clouds`}. This deletes them in the cloud, not just from this device.`;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || locked.length > 0) return;
    setBusy(true);
    setError(null);
    try {
      await deleteFiles(targets);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <Modal onClose={() => !busy && closeModal()} size="sm" labelledBy="delete-title" closeOnOverlay={!busy}>
      <form onSubmit={submit}>
        <div className="modal-head modal-head--compact">
          <div className="dialog-title-row">
            <span className="dialog-icon dialog-icon--danger">
              <Trash2 size={16} />
            </span>
            <div>
              <h2 id="delete-title">{title}</h2>
            </div>
          </div>
          <button type="button" className="icon-btn modal-close" onClick={closeModal} aria-label="Close" disabled={busy}>
            <X size={17} />
          </button>
        </div>
        <div className="modal-body modal-body--compact">
          <div className={cx('delete-preview', targets.length > 1 && 'is-multi')}>
            {targets.slice(0, 4).map((f) => (
              <div className="delete-preview-row" key={`${f.accountId}:${f.path}`}>
                <FileGlyph file={f} size={26} />
                <span className="delete-preview-name" title={f.name}>
                  {f.name}
                </span>
                <span className="delete-preview-cloud">{f.accountName}</span>
              </div>
            ))}
            {targets.length > 4 ? <div className="delete-preview-more">+ {targets.length - 4} more</div> : null}
          </div>
          <p className="dialog-copy">{body}</p>
          {anyDir ? (
            <p className="dialog-copy dialog-copy--muted">Folders are deleted together with everything inside them.</p>
          ) : null}
          {locked.length > 0 ? (
            <div className="inline-alert inline-alert--lock" role="alert">
              <LockKeyhole size={15} />
              <span>
                <strong>
                  {locked.length === 1
                    ? `“${locked[0].name}” is ${locked[0].lock?.mode === 'read' ? 'opened in a mounted drive — read only' : 'being edited in SkyFiles'}.`
                    : `${locked.length} selected items are open in other apps.`}
                </strong>{' '}
                Close {locked.length === 1 ? 'it' : 'them'} or eject the mounted drive before deleting — locked items are never removed.
              </span>
            </div>
          ) : null}
          {error ? (
            <div className="form-error" role="alert">
              <Info size={15} />
              <span>{error}</span>
            </div>
          ) : null}
        </div>
        <div className="modal-foot modal-foot--compact">
          <button type="button" className="btn btn-ghost" onClick={closeModal} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className="btn btn-danger" data-busy={busy || undefined} disabled={busy || locked.length > 0} title={locked.length > 0 ? 'Locked items can’t be deleted' : undefined}>
            {busy ? <Loader2 size={15} className="spin" /> : <Trash2 size={15} />}
            {busy ? 'Deleting…' : single ? 'Delete' : `Delete ${targets.length} items`}
          </button>
        </div>
      </form>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Mount actions: unmount / delete configuration / info                */
/* ------------------------------------------------------------------ */

export function MountConfirmDialog() {
  const { modal, startMountConfig, closeModal } = useApp();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  if (modal?.type !== 'mountConfirm') return null;
  const config = modal.config;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await startMountConfig(config.id);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <Modal onClose={() => !busy && closeModal()} size="sm" labelledBy="mount-confirm-title" closeOnOverlay={!busy}>
      <form onSubmit={submit}>
        <div className="modal-head modal-head--compact">
          <div className="dialog-title-row">
            <span className="dialog-icon">
              <HardDriveDownload size={17} />
            </span>
            <div>
              <h2 id="mount-confirm-title">Mount “{config.scopeName}”?</h2>
            </div>
          </div>
          <button type="button" className="icon-btn modal-close" onClick={closeModal} aria-label="Close" disabled={busy}>
            <X size={17} />
          </button>
        </div>
        <div className="modal-body modal-body--compact">
          <dl className="meta-list">
            <div className="meta-row">
              <dt>Mode</dt>
              <dd>{config.mode === 'fuse' ? 'FUSE local drive' : 'WebDAV share'}</dd>
            </div>
            <div className="meta-row meta-row--stack">
              <dt>{config.mode === 'fuse' ? 'Mount path' : 'WebDAV URL'}</dt>
              <dd>{config.mode === 'fuse' ? config.target || '—' : 'A loopback WebDAV URL is created when the mount starts.'}</dd>
            </div>
          </dl>
          {error ? (
            <div className="form-error" role="alert">
              <Info size={15} />
              <span>{error}</span>
            </div>
          ) : null}
        </div>
        <div className="modal-foot modal-foot--compact">
          <button type="button" className="btn btn-ghost" onClick={closeModal} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" data-busy={busy || undefined} disabled={busy}>
            {busy ? <Loader2 size={15} className="spin" /> : <HardDriveDownload size={15} />}
            {busy ? 'Mounting…' : 'Mount'}
          </button>
        </div>
      </form>
    </Modal>
  );
}

export function UnmountMountDialog() {
  const { modal, transfers, orderedFiles, unmountMount, closeModal } = useApp();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  if (modal?.type !== 'unmountMount') return null;
  const mount = modal.mount;

  const inScope = (accountId: string | undefined) =>
    mount.scope === 'all' || (accountId !== undefined && accountId === mount.scope);
  const activeOps = transfers.filter(
    (t) => (t.status === 'running' || t.status === 'verifying' || t.status === 'queued') && inScope(t.accountId),
  );
  const lockedFiles = orderedFiles.filter((f) => f.lock && inScope(f.accountId));
  const opLabel = (t: (typeof activeOps)[number]) =>
    `${t.kind === 'upload' ? 'Uploading' : 'Downloading'} “${t.name}”${
      t.totalBytes > 0 ? ` — ${Math.round((t.transferredBytes / t.totalBytes) * 100)}%` : ''
    }${t.status === 'queued' ? ' (queued)' : t.status === 'verifying' ? ' (verifying)' : ''}`;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await unmountMount(mount.id);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <Modal onClose={() => !busy && closeModal()} size="sm" labelledBy="unmount-mount-title" closeOnOverlay={!busy}>
      <form onSubmit={submit}>
        <div className="modal-head modal-head--compact">
          <div className="dialog-title-row">
            <span className="dialog-icon">
              <Unplug size={17} />
            </span>
            <div>
              <h2 id="unmount-mount-title">Unmount “{mount.scopeName}”?</h2>
            </div>
          </div>
          <button type="button" className="icon-btn modal-close" onClick={closeModal} aria-label="Close" disabled={busy}>
            <X size={17} />
          </button>
        </div>
        <div className="modal-body modal-body--compact">
          <p className="dialog-copy">
            “{mount.scopeName}” stops being available as a {mount.mode === 'fuse' ? 'local drive' : 'WebDAV share'} at{' '}
            <code>{mount.location}</code>. The saved mount configuration is kept, so you can mount it again any time — no cloud
            files are changed.
          </p>
          {activeOps.length > 0 || lockedFiles.length > 0 ? (
            <div className="inline-alert inline-alert--warn" role="alert">
              <AlertTriangle size={15} />
              <span>
                <strong>Operations are still in progress on this mount:</strong>
                <ul className="mount-op-list">
                  {activeOps.slice(0, 4).map((t) => (
                    <li key={t.id}>{opLabel(t)}</li>
                  ))}
                  {activeOps.length > 4 ? <li>+ {activeOps.length - 4} more</li> : null}
                  {lockedFiles.slice(0, 3).map((f) => (
                    <li key={`${f.accountId}:${f.path}`}>“{f.name}” is open in another app</li>
                  ))}
                  {lockedFiles.length > 3 ? <li>+ {lockedFiles.length - 3} more locked items</li> : null}
                </ul>
                Unmounting interrupts them; unfinished transfers can be resumed later.
              </span>
            </div>
          ) : null}
          {error ? (
            <div className="form-error" role="alert">
              <Info size={15} />
              <span>{error}</span>
            </div>
          ) : null}
        </div>
        <div className="modal-foot modal-foot--compact">
          <button type="button" className="btn btn-ghost" onClick={closeModal} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" data-busy={busy || undefined} disabled={busy}>
            {busy ? <Loader2 size={15} className="spin" /> : <Unplug size={15} />}
            {busy ? 'Unmounting…' : 'Unmount'}
          </button>
        </div>
      </form>
    </Modal>
  );
}

export function DeleteMountConfigDialog() {
  const { modal, deleteMountConfig, closeModal } = useApp();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  if (modal?.type !== 'deleteMountConfig') return null;
  const config = modal.config;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await deleteMountConfig(config.id);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  return (
    <Modal onClose={() => !busy && closeModal()} size="sm" labelledBy="delete-mount-title" closeOnOverlay={!busy}>
      <form onSubmit={submit}>
        <div className="modal-head modal-head--compact">
          <div className="dialog-title-row">
            <span className="dialog-icon dialog-icon--danger">
              <Trash2 size={16} />
            </span>
            <div>
              <h2 id="delete-mount-title">Delete mount configuration?</h2>
            </div>
          </div>
          <button type="button" className="icon-btn modal-close" onClick={closeModal} aria-label="Close" disabled={busy}>
            <X size={17} />
          </button>
        </div>
        <div className="modal-body modal-body--compact">
          <p className="dialog-copy">
            The saved {config.mode === 'fuse' ? 'FUSE drive' : 'WebDAV share'} setup
            {config.target ? (
              <>
                {' '}
                for <code>{config.target}</code>
              </>
            ) : (
              ''
            )}{' '}
            is permanently deleted from this device. <strong>No cloud files are deleted</strong> — you can create a fresh mount
            for this cloud any time.
          </p>
          {error ? (
            <div className="form-error" role="alert">
              <Info size={15} />
              <span>{error}</span>
            </div>
          ) : null}
        </div>
        <div className="modal-foot modal-foot--compact">
          <button type="button" className="btn btn-ghost" onClick={closeModal} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className="btn btn-danger" data-busy={busy || undefined} disabled={busy}>
            {busy ? <Loader2 size={15} className="spin" /> : <Trash2 size={15} />}
            {busy ? 'Deleting…' : 'Delete configuration'}
          </button>
        </div>
      </form>
    </Modal>
  );
}

export function MountInfoDialog() {
  const { modal, copyText, closeModal } = useApp();

  if (modal?.type !== 'mountInfo') return null;
  const { mount, config } = modal;
  const scopeName = mount?.scopeName ?? config?.scopeName ?? 'Mount';
  const live = Boolean(mount);
  const mode = mount?.mode ?? config?.mode ?? 'fuse';
  const location = mount?.location ?? (config?.target || (mode === 'webdav' ? 'Created when mounted (loopback WebDAV URL)' : '—'));
  const fmtDate = (iso?: string) => (iso ? new Date(iso).toLocaleString() : '—');

  return (
    <Modal onClose={closeModal} size="sm" labelledBy="mount-info-title">
      <div className="modal-head modal-head--compact">
        <div className="dialog-title-row">
          <span className="dialog-icon">
            <Info size={17} />
          </span>
          <div>
            <h2 id="mount-info-title" title={scopeName}>{scopeName}</h2>
          </div>
        </div>
        <button type="button" className="icon-btn modal-close" onClick={closeModal} aria-label="Close">
          <X size={17} />
        </button>
      </div>
      <div className="modal-body modal-body--compact">
        <dl className="meta-list">
          <div className="meta-row">
            <dt>Status</dt>
            <dd>{live ? 'Mounted' : 'Unmounted'}</dd>
          </div>
          <div className="meta-row">
            <dt>Mode</dt>
            <dd>{mode === 'fuse' ? 'FUSE local drive' : 'WebDAV share'}</dd>
          </div>
          <div className="meta-row">
            <dt>{mode === 'fuse' ? 'Mount path' : 'WebDAV URL'}</dt>
            <dd>
              <button type="button" className="meta-path" onClick={() => void copyText(location, 'Location')} title="Copy">
                <code>{location}</code>
                <Copy size={12.5} />
              </button>
            </dd>
          </div>
          {live && mount?.startedAt ? (
            <div className="meta-row">
              <dt>Mounted at</dt>
              <dd>{fmtDate(mount.startedAt)}</dd>
            </div>
          ) : null}
          {live && mount?.pid ? (
            <div className="meta-row">
              <dt>Serving process</dt>
              <dd>PID {mount.pid}</dd>
            </div>
          ) : null}
          {live && mode === 'webdav' ? (
            <>
              <div className="meta-row">
                <dt>Username</dt>
                <dd>
                  <code>{mount?.username ?? 'skyfiles'}</code>
                </dd>
              </div>
              {mount?.token ? (
                <div className="meta-row meta-row--stack">
                  <dt>Access token</dt>
                  <dd>
                    <button type="button" className="meta-path" onClick={() => void copyText(mount.token ?? '', 'Access token')} title="Copy access token">
                      <code>{mount.token}</code>
                      <Copy size={12.5} />
                    </button>
                  </dd>
                </div>
              ) : null}
            </>
          ) : null}
          {config ? (
            <>
              <div className="meta-row">
                <dt>Configuration created</dt>
                <dd>{fmtDate(config.createdAt)}</dd>
              </div>
              <div className="meta-row">
                <dt>Configuration updated</dt>
                <dd>{fmtDate(config.updatedAt)}</dd>
              </div>
            </>
          ) : (
            <div className="meta-row meta-row--stack">
              <dt>Configuration</dt>
              <dd>None saved — this mount predates saved mount configurations.</dd>
            </div>
          )}
        </dl>
      </div>
      <div className="modal-foot modal-foot--compact">
        <button type="button" className="btn btn-primary" onClick={closeModal}>
          Done
        </button>
      </div>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Uninstall / remove local data                                       */
/* ------------------------------------------------------------------ */

const REMOVE_ITEMS = [
  'Cached thumbnails, hot cache and pinned offline files',
  'Connected cloud accounts and their saved credentials',
  'Active mounts, recent history and SkyFiles Engine settings',
];

export function UninstallDialog() {
  const { modal, removeLocalData, closeModal } = useApp();
  const [confirmed, setConfirmed] = useState(false);
  const [busy, setBusy] = useState(false);

  if (modal?.type !== 'uninstall') return null;

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!confirmed || busy) return;
    setBusy(true);
    await removeLocalData();
    // The store closes this dialog when the reset succeeds.
  };

  return (
    <Modal onClose={() => !busy && closeModal()} size="md" labelledBy="uninstall-title" closeOnOverlay={!busy} className="danger-modal">
      <form onSubmit={submit}>
        <div className="modal-head modal-head--compact">
          <div className="dialog-title-row">
            <span className="dialog-icon dialog-icon--danger dialog-icon--lg">
              <AlertTriangle size={19} />
            </span>
            <div>
              <span className="modal-eyebrow modal-eyebrow--danger">Danger zone</span>
              <h2 id="uninstall-title">Remove local data and uninstall SkyFiles?</h2>
            </div>
          </div>
          <button type="button" className="icon-btn modal-close" onClick={closeModal} aria-label="Close" disabled={busy}>
            <X size={17} />
          </button>
        </div>
        <div className="modal-body modal-body--compact">
          <p className="dialog-copy">
            This wipes everything SkyFiles keeps on this computer. Your files in the cloud are <strong>not</strong> deleted.
          </p>
          <ul className="danger-list">
            {REMOVE_ITEMS.map((item) => (
              <li key={item}>
                <span className="danger-list-mark is-remove">
                  <X size={11} strokeWidth={3} />
                </span>
                <span>
                  <strong>Removed:</strong> {item}
                </span>
              </li>
            ))}
            <li className="is-safe">
              <span className="danger-list-mark is-keep">
                <Check size={11} strokeWidth={3} />
              </span>
              <span>
                <strong>Left untouched:</strong> shared components such as WinFsp and macFUSE, and every file in your cloud accounts.
              </span>
            </li>
          </ul>
          <div className="inline-alert inline-alert--warn">
            <Info size={15} />
            <span>
              After this, SkyFiles starts fresh in this tab: no accounts, no mounts, default settings and an empty cache. This can’t be
              undone.
            </span>
          </div>
          <label className={cx('check-row', confirmed && 'is-checked')}>
            <input
              type="checkbox"
              checked={confirmed}
              onChange={(e) => setConfirmed(e.target.checked)}
              disabled={busy}
            />
            <span className="check-box" aria-hidden="true">
              {confirmed ? <Check size={13} strokeWidth={3} /> : null}
            </span>
            <span>
              I understand that offline files, accounts and credentials will be removed from this computer.
            </span>
          </label>
        </div>
        <div className="modal-foot modal-foot--compact">
          <button type="button" className="btn btn-secondary" onClick={closeModal} disabled={busy}>
            Cancel
          </button>
          <button type="submit" className="btn btn-danger" disabled={!confirmed || busy}>
            {busy ? <Loader2 size={15} className="spin" /> : <Trash2 size={15} />}
            {busy ? 'Removing local data…' : 'Remove local data'}
          </button>
        </div>
      </form>
    </Modal>
  );
}

/* ------------------------------------------------------------------ */
/* Lightbox (full-screen image preview)                                */
/* ------------------------------------------------------------------ */

export function Lightbox() {
  const { modal, closeModal, downloadFile, copyText } = useApp();
  const file: RemoteFile | null = modal?.type === 'lightbox' ? modal.file : null;
  const closeRef = useRef(closeModal);
  closeRef.current = closeModal;

  // Inline rendering for binary types that have no generated preview:
  // fetch bounded real bytes (desktop daemon) and hand the viewer a blob
  // URL — PDF document, full-res image, or audio player. In the browser
  // demo the mock returns no bytes and we fall back to generated artwork.
  const [blobUrl, setBlobUrl] = useState<string | null>(null);
  useEffect(() => {
    setBlobUrl(null);
    if (!file) return;
    const needBlob =
      file.kind === 'pdf' || file.kind === 'audio' || (file.kind === 'image' && !file.thumbnailUrl);
    if (!needBlob) return;
    let url: string | null = null;
    let cancelled = false;
    void api
      .readFileData({ accountId: file.accountId, path: file.path })
      .then((res) => {
        if (cancelled || !res.data) return;
        const binary = atob(res.data);
        const bytes = new Uint8Array(binary.length);
        for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
        const blob = new Blob([bytes.buffer], {
          type: res.mimeType || file.mimeType || 'application/octet-stream',
        });
        url = URL.createObjectURL(blob);
        setBlobUrl(url);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
      if (url) URL.revokeObjectURL(url);
    };
  }, [file]);

  useEffect(() => {
    if (!file) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        if (document.fullscreenElement) return;
        e.preventDefault();
        e.stopPropagation();
        closeRef.current();
      }
    };
    document.addEventListener('keydown', onKey);
    document.body.classList.add('has-lightbox');
    return () => {
      document.removeEventListener('keydown', onKey);
      document.body.classList.remove('has-lightbox');
    };
  }, [file]);

  if (!file || modal?.type !== 'lightbox') return null;

  const isVideo = file.preview?.art === 'video';
  const videoSubtitle = [
    file.accountName,
    file.playback?.videoCodec,
    isVideo ? 'in-app player' : 'local 720p thumbnail',
  ]
    .filter(Boolean)
    .join(' · ');

  return createPortal(
    <div
      className={cx('lightbox', isVideo && 'lightbox--video')}
      role="dialog"
      aria-modal="true"
      aria-label={isVideo ? `${file.name} in-app video player` : `${file.name} full-screen preview`}
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) closeModal();
      }}
    >
      <div className="lightbox-top">
        <div className="lightbox-title">
          <span className="lightbox-glyph">
            <ProviderGlyph provider={file.provider} size={16} />
          </span>
          <div className="lightbox-title-text">
            <strong>{file.name}</strong>
            <span>{videoSubtitle}</span>
          </div>
        </div>
        <div className="lightbox-actions">
          <button type="button" className="lb-btn" onClick={() => void downloadFile(file)}>
            <Download size={15} /> <span>Download</span>
          </button>
          <button type="button" className="lb-btn" onClick={() => void copyText(unifiedPath(file), 'Path')}>
            <Copy size={15} /> <span>Copy path</span>
          </button>
          <button type="button" className="lb-btn lb-close" onClick={closeModal} aria-label="Close preview" title="Close (Esc)">
            <X size={18} />
          </button>
        </div>
      </div>
      {isVideo ? (
        <div className="lightbox-stage lightbox-stage--video">
          <VideoPlayer file={file} />
        </div>
      ) : file.preview?.text ? (
        <div className="lightbox-stage">
          <pre className="lightbox-text">{file.preview.text}</pre>
        </div>
      ) : file.kind === 'pdf' && blobUrl ? (
        <div className="lightbox-stage">
          <iframe className="lightbox-pdf" src={blobUrl} title={file.name} />
        </div>
      ) : file.kind === 'audio' && blobUrl ? (
        <div className="lightbox-stage">
          <audio className="lightbox-audio" controls src={blobUrl} />
        </div>
      ) : file.kind === 'image' && blobUrl ? (
        <div className="lightbox-stage">
          <div className="lightbox-art">
            <img src={blobUrl} alt={file.name} />
          </div>
        </div>
      ) : (
        <div className="lightbox-stage">
          <div className="lightbox-art">
            <Thumbnail file={file} />
          </div>
        </div>
      )}
    </div>,
    document.body,
  );
}


