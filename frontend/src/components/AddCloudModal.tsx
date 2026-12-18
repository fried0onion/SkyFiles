import { useEffect, useMemo, useRef, useState, type FormEvent } from 'react';
import {
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  Eye,
  EyeOff,
  ExternalLink,
  Info,
  Loader2,
  Lock,
  Plus,
  ShieldCheck,
  Sparkles,
  X,
} from 'lucide-react';
import { api, ApiError, type FieldSpec, type ProviderSpec } from '../api';
import { cx } from '../lib/cx';
import { errorMessage, useApp } from '../state/store';
import { Modal } from './Modal';
import { ProviderTile } from './ProviderGlyph';

const DEFAULT_NAMES: Record<string, string> = {
  gdrive: 'Google Drive',
  dropbox: 'Dropbox',
  onedrive: 'OneDrive',
  s3: 'Studio Archive',
  webdav: 'Nextcloud',
  local: 'Local Folder',
  demo: 'Demo cloud',
};

const CONNECT_LABELS: Record<string, string> = {
  gdrive: 'Connect with Google',
  dropbox: 'Connect with Dropbox',
  onedrive: 'Connect with Microsoft',
};

function uniqueName(base: string, existing: string[]): string {
  if (!existing.some((n) => n.toLowerCase() === base.toLowerCase())) return base;
  for (let i = 2; i < 100; i += 1) {
    const candidate = `${base} ${i}`;
    if (!existing.some((n) => n.toLowerCase() === candidate.toLowerCase())) return candidate;
  }
  return base;
}

function defaultsFor(spec: ProviderSpec): Record<string, string> {
  const out: Record<string, string> = {};
  for (const f of spec.fields) {
    if (f.type === 'choice' && f.default) out[f.key] = f.default;
  }
  return out;
}

function FieldControl({
  field,
  value,
  onChange,
  error,
  showSecret,
  onToggleSecret,
}: {
  field: FieldSpec;
  value: string;
  onChange(next: string): void;
  error?: string;
  showSecret: boolean;
  onToggleSecret(): void;
}) {
  const id = `field-${field.key}`;
  if (field.type === 'choice') {
    return (
      <div className="field">
        <label htmlFor={id}>{field.label}</label>
        <div className="select-wrap">
          <select id={id} className="select-input" value={value || field.default || ''} onChange={(e) => onChange(e.target.value)}>
            {(field.choices ?? []).map((c) => (
              <option key={c.value} value={c.value}>
                {c.label}
              </option>
            ))}
          </select>
          <ChevronDown size={14} className="select-chev" aria-hidden="true" />
        </div>
        {field.help ? <p className="field-help">{field.help}</p> : null}
      </div>
    );
  }
  const isSecret = field.secret || field.type === 'secret';
  return (
    <div className={cx('field', error && 'has-error')}>
      <label htmlFor={id}>
        <span>
          {field.label}
          {field.required ? <span className="req"> *</span> : <span className="opt"> · optional</span>}
        </span>
        {isSecret ? (
          <span className="field-tag">
            <Lock size={9.5} /> secret
          </span>
        ) : null}
      </label>
      <div className="input-wrap">
        <input
          id={id}
          type={isSecret && !showSecret ? 'password' : 'text'}
          value={value}
          placeholder={field.placeholder}
          onChange={(e) => onChange(e.target.value)}
          autoComplete="off"
          spellCheck={false}
          aria-invalid={Boolean(error)}
          aria-describedby={error ? `${id}-err` : field.help ? `${id}-help` : undefined}
        />
        {isSecret ? (
          <button
            type="button"
            className="input-affix"
            onClick={onToggleSecret}
            aria-label={showSecret ? 'Hide value' : 'Show value'}
            title={showSecret ? 'Hide' : 'Show'}
          >
            {showSecret ? <EyeOff size={15} /> : <Eye size={15} />}
          </button>
        ) : null}
      </div>
      {error ? (
        <p className="field-error" id={`${id}-err`}>
          {error}
        </p>
      ) : field.help ? (
        <p className="field-help" id={`${id}-help`}>
          {field.help}
        </p>
      ) : null}
    </div>
  );
}

export function AddCloudModal() {
  const { providers, accounts, addCloud, closeModal, modal } = useApp();
  const [step, setStep] = useState<1 | 2>(1);
  const [provider, setProvider] = useState<ProviderSpec | null>(null);
  const [name, setName] = useState('');
  const [values, setValues] = useState<Record<string, string>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [showSecrets, setShowSecrets] = useState<Record<string, boolean>>({});
  const nameRef = useRef<HTMLInputElement>(null);
  const firstCardRef = useRef<HTMLButtonElement>(null);

  const existingNames = useMemo(() => accounts.map((a) => a.name), [accounts]);

  useEffect(() => {
    const t = window.setTimeout(() => {
      if (step === 2) nameRef.current?.focus({ preventScroll: true });
      else firstCardRef.current?.focus({ preventScroll: true });
    }, 60);
    return () => window.clearTimeout(t);
  }, [step]);

  if (modal?.type !== 'addCloud') return null;

  const close = () => {
    if (!busy) closeModal();
  };

  const pickProvider = (p: ProviderSpec) => {
    setProvider(p);
    setName(uniqueName(DEFAULT_NAMES[p.id] ?? p.name, existingNames));
    setValues(defaultsFor(p));
    setErrors({});
    setFormError(null);
    setShowSecrets({});
    setStep(2);
  };

  const goBack = () => {
    if (busy) return;
    setStep(1);
    setErrors({});
    setFormError(null);
  };

  const isRealHost = api.kind === 'wails';
  const visibleFields = (provider?.fields ?? []).filter(
    (f) => !(provider?.oauth && f.key === 'refresh_token'),
  );

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (!provider || busy) return;
    const nextErrors: Record<string, string> = {};
    if (!name.trim()) nextErrors.__name = 'Give this account a display name.';
    for (const f of visibleFields) {
      if (f.required && !(values[f.key] ?? '').trim()) nextErrors[f.key] = `${f.label} is required.`;
    }
    if (Object.keys(nextErrors).length) {
      setErrors(nextErrors);
      setFormError('Fill in the required fields below to continue.');
      return;
    }
    setErrors({});
    setFormError(null);
    setBusy(true);
    try {
      await addCloud({ provider: provider.id, name: name.trim(), fields: { ...values } });
    } catch (err) {
      setFormError(errorMessage(err));
      if (err instanceof ApiError && err.code === 'exists') {
        setErrors({ __name: errorMessage(err) });
      }
      setBusy(false);
    }
  };

  const nextStepTitle = step === 1 ? 'Where do your files live?' : `Connect ${provider?.name ?? 'cloud'}`;
  const submitLabel = !provider
    ? 'Add cloud'
    : CONNECT_LABELS[provider.id] ?? (provider.id === 'demo' ? 'Add demo cloud' : 'Add cloud');
  const busyLabel = provider?.oauth ? 'Waiting for sign-in…' : 'Adding cloud…';
  const isOAuth = Boolean(provider?.oauth);
  const requiredFields = visibleFields.filter((f) => f.required);
  const optionalFields = visibleFields.filter((f) => !f.required);
  const connectedCount = (id: string) => accounts.filter((a) => a.provider === id).length;

  return (
    <Modal onClose={close} size="lg" labelledBy="addcloud-title" closeOnOverlay={!busy} className="addcloud-modal">
      <div className="modal-head wizard-head">
        <div className="wizard-head-text">
          <span className="modal-eyebrow">
            Add a cloud <span className="eyebrow-dot">·</span> Step {step} of 2
          </span>
          <h2 id="addcloud-title">{nextStepTitle}</h2>
          <p className="modal-sub">
            {step === 1
              ? 'Pick a cloud, object store or a folder on this computer. You can add more at any time.'
              : 'Name this account and enter what SkyFiles needs to reach it.'}
          </p>
        </div>
        <button type="button" className="icon-btn modal-close" onClick={close} aria-label="Close" title="Close" disabled={busy}>
          <X size={17} />
        </button>
      </div>
      <div className="wizard-progress" aria-hidden="true">
        <span className={cx('wizard-seg', step >= 1 && 'is-on')} />
        <span className={cx('wizard-seg', step >= 2 && 'is-on')} />
      </div>

      {step === 1 ? (
        <>
          <div className="modal-body provider-body">
            <div className="provider-grid" role="list" aria-label="Providers">
              {providers.map((p, index) => {
                const count = connectedCount(p.id);
                return (
                  <button
                    key={p.id}
                    ref={index === 0 ? firstCardRef : undefined}
                    type="button"
                    role="listitem"
                    className="provider-card"
                    onClick={() => pickProvider(p)}
                    title={`Add ${p.name}`}
                  >
                    <ProviderTile provider={p.id} color={p.color} size={38} />
                    <span className="provider-info">
                      <span className="provider-name-row">
                        <span className="provider-name">{p.name}</span>
                        {count > 0 ? <span className="provider-connected">{count} connected</span> : null}
                        {p.id === 'demo' ? <span className="provider-tag">No account needed</span> : null}
                        {p.oauth ? <span className="provider-tag">OAuth</span> : null}
                      </span>
                      <span className="provider-desc">{p.description}</span>
                    </span>
                    <ChevronRight size={16} className="provider-chev" aria-hidden="true" />
                  </button>
                );
              })}
            </div>
          </div>
          <div className="modal-foot wizard-foot">
            <span className="foot-hint">
              <ShieldCheck size={14} /> Browser demo — nothing you type leaves this tab.
            </span>
            <div className="modal-foot-actions">
              <button type="button" className="btn btn-secondary" onClick={close}>
                Cancel
              </button>
            </div>
          </div>
        </>
      ) : provider ? (
        <form id="add-cloud-form" className="wizard-form-wrap" onSubmit={submit} noValidate>
          <div className="modal-body wizard-body">
            <aside className="wizard-aside">
              <div className="provider-summary">
                <ProviderTile provider={provider.id} color={provider.color} size={40} />
                <div>
                  <strong>{provider.name}</strong>
                  <p>{provider.description}</p>
                </div>
              </div>

              {provider.oauth ? (
                <div className="oauth-note">
                  <span className="oauth-note-icon">
                    <ExternalLink size={15} />
                  </span>
                  <div>
                    <strong>You’ll finish in your browser</strong>
                    <p>
                      {CONNECT_LABELS[provider.id]?.replace('Connect with ', '') ?? provider.name} opens in your browser to approve access.
                      SkyFiles never sees your password or stores your sign-in.
                    </p>
                  </div>
                </div>
              ) : null}

              {provider.id === 'demo' ? (
                <div className="aside-callout">
                  <Sparkles size={15} />
                  <p>
                    <strong>Nothing to enter.</strong> The demo cloud adds a small sample workspace — Documents, Photos, Projects and a
                    welcome note — that you can browse, pin, rename and mount.
                  </p>
                </div>
              ) : (
                <ul className="aside-points">
                  <li>Files stream on demand — nothing is mirrored to disk.</li>
                  <li>One local 720p thumbnail per file, never uploaded.</li>
                  <li>Mount it as a drive later from the Mounts page.</li>
                </ul>
              )}

              <div className="demo-note">
                <ShieldCheck size={14} />
                <p>
                  <strong>Browser demo.</strong> Credentials are handed to the in-memory mock backend for this tab only. Nothing is saved to
                  disk or sent over the network.
                </p>
              </div>
            </aside>

            <div className="wizard-form">
              <div className={cx('field', errors.__name && 'has-error')}>
                <label htmlFor="field-name">
                  <span>
                    Account display name<span className="req"> *</span>
                  </span>
                </label>
                <div className="input-wrap">
                  <input
                    id="field-name"
                    ref={nameRef}
                    type="text"
                    value={name}
                    placeholder="e.g. Studio Archive"
                    onChange={(e) => {
                      setName(e.target.value);
                      if (errors.__name) setErrors((prev) => ({ ...prev, __name: '' }));
                    }}
                    autoComplete="off"
                    spellCheck={false}
                    aria-invalid={Boolean(errors.__name)}
                  />
                </div>
                {errors.__name ? (
                  <p className="field-error">{errors.__name}</p>
                ) : (
                  <p className="field-help">Shown in the sidebar, breadcrumbs and mount dialogs — and used as the folder in the unified filesystem.</p>
                )}
              </div>

              {requiredFields.map((f) => (
                <FieldControl
                  key={f.key}
                  field={f}
                  value={values[f.key] ?? ''}
                  onChange={(next) => {
                    setValues((prev) => ({ ...prev, [f.key]: next }));
                    if (errors[f.key]) setErrors((prev) => ({ ...prev, [f.key]: '' }));
                  }}
                  error={errors[f.key]}
                  showSecret={Boolean(showSecrets[f.key])}
                  onToggleSecret={() => setShowSecrets((prev) => ({ ...prev, [f.key]: !prev[f.key] }))}
                />
              ))}

              {optionalFields.length > 0 && isOAuth && !isRealHost ? (
                <details className="advanced">
                  <summary>
                    <span>Advanced · use your own OAuth client</span>
                    <ChevronDown size={14} className="advanced-chev" />
                  </summary>
                  <div className="advanced-body">
                    <p className="advanced-note">
                      <Info size={13} /> Optional for managed deployments. Leave blank to use the SkyFiles OAuth app.
                    </p>
                    {optionalFields.map((f) => (
                      <FieldControl
                        key={f.key}
                        field={f}
                        value={values[f.key] ?? ''}
                        onChange={(next) => setValues((prev) => ({ ...prev, [f.key]: next }))}
                        error={errors[f.key]}
                        showSecret={Boolean(showSecrets[f.key])}
                        onToggleSecret={() => setShowSecrets((prev) => ({ ...prev, [f.key]: !prev[f.key] }))}
                      />
                    ))}
                  </div>
                </details>
              ) : null}

              {isRealHost && isOAuth ? (
                <div className="oauth-note">
                  <span className="oauth-note-icon">
                    <Info size={15} />
                  </span>
                  <div>
                    <strong>Bring your own OAuth client</strong>
                    <p>
                      This open-source build has no shared OAuth app. Create a desktop/public OAuth client in the
                      provider’s developer console and enter its client ID (and secret, if your provider issues one).
                      SkyFiles opens your browser for consent and stores the encrypted refresh token in its local vault.
                    </p>
                  </div>
                </div>
              ) : null}

              {optionalFields.length > 0 && (!isOAuth || isRealHost)
                ? optionalFields.map((f) => (
                    <FieldControl
                      key={f.key}
                      field={f}
                      value={values[f.key] ?? ''}
                      onChange={(next) => setValues((prev) => ({ ...prev, [f.key]: next }))}
                      error={errors[f.key]}
                      showSecret={Boolean(showSecrets[f.key])}
                      onToggleSecret={() => setShowSecrets((prev) => ({ ...prev, [f.key]: !prev[f.key] }))}
                    />
                  ))
                : null}

              {formError ? (
                <div className="form-error" role="alert">
                  <Info size={15} />
                  <span>{formError}</span>
                </div>
              ) : null}
            </div>
          </div>

          <div className="modal-foot wizard-foot">
            <span className="foot-hint">
              <ShieldCheck size={14} /> Demo mode — credentials stay in this tab’s memory.
            </span>
            <div className="modal-foot-actions">
              <button type="button" className="btn btn-ghost" onClick={close} disabled={busy}>
                Cancel
              </button>
              <button type="button" className="btn btn-secondary" onClick={goBack} disabled={busy}>
                <ArrowLeft size={15} /> Back
              </button>
              <button type="submit" form="add-cloud-form" className="btn btn-primary" disabled={busy}>
                {busy ? (
                  <Loader2 size={15} className="spin" />
                ) : provider.oauth ? (
                  <ExternalLink size={15} />
                ) : (
                  <Plus size={15.5} />
                )}
                {busy ? busyLabel : submitLabel}
              </button>
            </div>
          </div>
        </form>
      ) : null}
    </Modal>
  );
}
