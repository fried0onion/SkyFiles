import { useEffect, useState, type FormEvent } from 'react';
import {
  ChevronDown,
  Globe,
  HardDrive,
  Info,
  Loader2,
  Plus,
  Sparkles,
  X,
} from 'lucide-react';
import type { Account, MountMode, MountRecord, MountSuggestion } from '../api';
import { cx } from '../lib/cx';
import { errorMessage, useApp } from '../state/store';
import { Modal } from './Modal';
import { ProviderGlyph } from './ProviderGlyph';

const MODES: { value: MountMode; title: string; tag?: string; desc: string; icon: typeof Sparkles }[] = [
  {
    value: 'auto',
    title: 'Auto',
    tag: 'Recommended',
    desc: 'FUSE when the driver is available, WebDAV otherwise.',
    icon: Sparkles,
  },
  {
    value: 'fuse',
    title: 'FUSE',
    desc: 'A native local drive via WinFsp, macFUSE or kernel FUSE.',
    icon: HardDrive,
  },
  {
    value: 'webdav',
    title: 'WebDAV',
    desc: 'A local WebDAV URL. No kernel driver needed.',
    icon: Globe,
  },
];

function pickInitialScope(preferred: string | undefined, accounts: Account[], mounts: MountRecord[]): string {
  if (preferred && accounts.some((a) => a.id === preferred)) return preferred;
  const mounted = new Set(mounts.map((m) => m.scope));
  const free = accounts.find((a) => !mounted.has(a.id));
  return free?.id ?? accounts[0]?.id ?? '';
}

export function MountDialog() {
  const { modal, accounts, mounts, mountConfigs, suggestMount, createMount, updateMountConfig, closeModal } = useApp();
  const state = modal?.type === 'mount' ? modal : null;
  const editingConfig = state?.configId ? (mountConfigs.find((c) => c.id === state.configId) ?? null) : null;

  const [scope, setScope] = useState<string>(() =>
    editingConfig ? editingConfig.scope : pickInitialScope(state?.scope, accounts, mounts),
  );
  const [mode, setMode] = useState<MountMode>(() => editingConfig?.mode ?? state?.mode ?? 'auto');
  const [suggestion, setSuggestion] = useState<MountSuggestion | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const existing = mounts.find((m) => m.scope === scope) ?? null;
  const scopeAccount = accounts.find((a) => a.id === scope) ?? null;

  useEffect(() => {
    let alive = true;
    setSuggestion(null);
    setError(null);
    suggestMount({ scope, mode })
      .then((res) => {
        if (alive) setSuggestion(res);
      })
      .catch((err) => {
        if (alive) setError(errorMessage(err));
      });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [scope, mode]);

  if (modal?.type !== 'mount') return null;

  const close = () => {
    if (!busy) closeModal();
  };

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || existing || !suggestion) return;
    setBusy(true);
    setError(null);
    try {
      if (editingConfig) {
        await updateMountConfig(editingConfig.id, { mode });
      } else {
        await createMount({ scope, mode });
      }
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  const resolvedMode = suggestion?.resolvedMode ?? (mode === 'webdav' ? 'webdav' : 'fuse');
  const targetLabel = suggestion?.kind === 'url' ? 'WebDAV URL' : 'Mount path';

  return (
    <Modal onClose={close} size="md" labelledBy="mount-dialog-title" closeOnOverlay={!busy} className="mount-dialog">
      <div className="modal-head">
        <div>
          <span className="modal-eyebrow">Mounts</span>
          <h2 id="mount-dialog-title">{editingConfig ? `Edit mount — ${editingConfig.scopeName}` : 'New mount'}</h2>
        </div>
        <button type="button" className="icon-btn modal-close" onClick={close} aria-label="Close" title="Close" disabled={busy}>
          <X size={17} />
        </button>
      </div>

      <form className="mount-form" onSubmit={submit}>
        <div className="modal-body">
          <div className="field">
            <label htmlFor="mount-scope">Scope</label>
            <div className="select-wrap select-wrap--with-glyph">
              <span className="select-glyph" aria-hidden="true">
                <ProviderGlyph provider={scopeAccount?.provider ?? 'local'} size={16} />
              </span>
              <select
                id="mount-scope"
                className="select-input"
                value={scope}
                onChange={(e) => setScope(e.target.value)}
                disabled={busy || Boolean(editingConfig)}
              >
                {accounts.length === 0 ? <option value="">Connect a cloud first</option> : null}
                {accounts.map((acc) => (
                  <option key={acc.id} value={acc.id}>
                    {acc.name}
                  </option>
                ))}
              </select>
              <ChevronDown size={15} className="select-chev" aria-hidden="true" />
            </div>
          </div>

          {existing ? (
            <div className="inline-alert inline-alert--warn" role="alert">
              <Info size={15} />
              <span>
                <strong>“{existing.scopeName}” is already mounted.</strong> It’s live at <code>{existing.location}</code> as a{' '}
                {existing.mode === 'fuse' ? 'FUSE drive' : 'WebDAV share'}. Unmount it on the Mounts page first to change its mode or location.
              </span>
            </div>
          ) : null}

          <div className="field">
            <span className="field-label" id="mount-mode-label">
              Mode
            </span>
            <div className="mode-grid" role="radiogroup" aria-labelledby="mount-mode-label">
              {(editingConfig ? MODES.filter((m) => m.value !== 'auto') : MODES).map((opt) => {
                const Icon = opt.icon;
                const selected = mode === opt.value;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    className={cx('mode-card', selected && 'is-selected')}
                    onClick={() => setMode(opt.value)}
                    disabled={busy}
                  >
                    <span className="mode-card-top">
                      <span className="mode-card-icon">
                        <Icon size={15} />
                      </span>
                      <span className="mode-card-title">{opt.title}</span>
                      <span className={cx('radio-dot', selected && 'is-on')} aria-hidden="true" />
                    </span>
                    {opt.tag ? <span className="mode-tag">{opt.tag}</span> : null}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="target-block">
            <div className="target-head">
              <span className="field-label">{targetLabel}</span>
              <span className={cx('target-chip', resolvedMode === 'fuse' ? 'target-chip--fuse' : 'target-chip--webdav')}>
                {resolvedMode === 'fuse' ? <HardDrive size={12} /> : <Globe size={12} />}
                {resolvedMode === 'fuse' ? 'FUSE drive' : 'WebDAV share'}
              </span>
            </div>
            <div className="target-box">
              {resolvedMode === 'fuse' ? <HardDrive size={16} /> : <Globe size={16} />}
              <code>{suggestion ? suggestion.location : 'Choosing the best target…'}</code>
            </div>
          </div>

          {error ? (
            <div className="form-error" role="alert">
              <Info size={15} />
              <span>{error}</span>
            </div>
          ) : null}
        </div>

        <div className="modal-foot wizard-foot">
          <div className="modal-foot-actions">
            <button type="button" className="btn btn-ghost" onClick={close} disabled={busy}>
              Cancel
            </button>
            <button type="submit" className="btn btn-primary" disabled={busy || Boolean(existing) || !suggestion}>
              {busy ? <Loader2 size={15} className="spin" /> : editingConfig ? <HardDrive size={15.5} /> : <Plus size={15.5} />}
              {busy ? (editingConfig ? 'Saving…' : 'Mounting…') : editingConfig ? 'Save changes' : 'Create mount'}
            </button>
          </div>
        </div>
        <span className="sr-only" aria-live="polite">
          Mounting one account
        </span>
      </form>
    </Modal>
  );
}
