import { useEffect, useRef, useState, type ReactNode } from 'react';
import {
  AlertTriangle,
  Check,
  Clapperboard,
  Copy,
  Database,
  Film,
  Folder,
  HardDrive,
  HardDriveDownload,
  Info,
  Loader2,
  Monitor,
  MonitorPlay,
  Moon,
  Palette,
  RefreshCw,
  ShieldCheck,
  Sun,
  Trash2,
} from 'lucide-react';
import type { Settings, Skin, ThemeMode, ViewName } from '../api';
import { cx } from '../lib/cx';
import { formatBytes, formatDateTime, pluralize } from '../lib/format';
import { SKIN_DESCRIPTION, SKIN_LABEL } from '../lib/platform';
import { useApp } from '../state/store';
import { LogoMark } from './Logo';

/* ------------------------------------------------------------------ */
/* Controls                                                            */
/* ------------------------------------------------------------------ */

function Toggle({
  checked,
  onChange,
  label,
  disabled,
}: {
  checked: boolean;
  onChange(next: boolean): void;
  label: string;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      className={cx('toggle', checked && 'is-on')}
      onClick={() => onChange(!checked)}
    >
      <span className="toggle-thumb" />
    </button>
  );
}

function SettingRow({
  title,
  desc,
  children,
  stack,
}: {
  title: string;
  desc?: ReactNode;
  children: ReactNode;
  stack?: boolean;
}) {
  return (
    <div className={cx('setting-row', stack && 'setting-row--stack')}>
      <div className="setting-text">
        <h3>{title}</h3>
        {desc ? <p>{desc}</p> : null}
      </div>
      <div className="setting-control">{children}</div>
    </div>
  );
}

function SectionCard({
  icon,
  title,
  desc,
  children,
  danger,
  id,
}: {
  icon: ReactNode;
  title: string;
  desc: string;
  children: ReactNode;
  danger?: boolean;
  id?: string;
}) {
  return (
    <section className={cx('settings-card', danger && 'settings-card--danger')} id={id} aria-label={title}>
      <header className="settings-card-head">
        <span className="settings-card-icon">{icon}</span>
        <div>
          <h2>{title}</h2>
          <p>{desc}</p>
        </div>
      </header>
      <div className="settings-card-body">{children}</div>
    </section>
  );
}

function NumberField({
  value,
  unit,
  min,
  max,
  step = 1,
  label,
  onCommit,
}: {
  value: number;
  unit: string;
  min: number;
  max: number;
  step?: number;
  label: string;
  onCommit(next: number): void;
}) {
  const [draft, setDraft] = useState(String(value));
  useEffect(() => {
    setDraft(String(value));
  }, [value]);

  const commit = () => {
    const parsed = Number(draft);
    if (!Number.isFinite(parsed) || draft.trim() === '') {
      setDraft(String(value));
      return;
    }
    const clamped = Math.min(max, Math.max(min, parsed));
    setDraft(String(clamped));
    if (clamped !== value) onCommit(clamped);
  };

  return (
    <span className="num-field">
      <input
        className="num-input"
        type="number"
        inputMode="decimal"
        aria-label={label}
        min={min}
        max={max}
        step={step}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === 'Enter') (e.target as HTMLInputElement).blur();
          if (e.key === 'Escape') {
            setDraft(String(value));
            (e.target as HTMLInputElement).blur();
          }
        }}
      />
      <span className="num-unit">{unit}</span>
    </span>
  );
}

function TextField({
  value,
  onCommit,
  label,
  placeholder,
  mono,
  width = 250,
}: {
  value: string;
  onCommit(next: string): void;
  label: string;
  placeholder?: string;
  mono?: boolean;
  width?: number;
}) {
  const [draft, setDraft] = useState(value);
  useEffect(() => {
    setDraft(value);
  }, [value]);
  const commit = () => {
    const next = draft.trim();
    if (!next) {
      setDraft(value);
      return;
    }
    if (next !== value) onCommit(next);
  };
  return (
    <input
      className={cx('text-input', mono && 'mono')}
      style={{ width }}
      type="text"
      aria-label={label}
      placeholder={placeholder}
      spellCheck={false}
      autoComplete="off"
      value={draft}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === 'Enter') (e.target as HTMLInputElement).blur();
        if (e.key === 'Escape') {
          setDraft(value);
          (e.target as HTMLInputElement).blur();
        }
      }}
    />
  );
}

/* ------------------------------------------------------------------ */
/* Settings page                                                       */
/* ------------------------------------------------------------------ */

const THEME_OPTIONS: { value: ThemeMode; label: string; icon: typeof Sun }[] = [
  { value: 'system', label: 'System', icon: Monitor },
  { value: 'light', label: 'Light', icon: Sun },
  { value: 'dark', label: 'Dark', icon: Moon },
];

const SKIN_OPTIONS: { value: Skin; label: string }[] = [
  { value: 'macos', label: 'macOS' },
  { value: 'windows', label: 'Windows' },
  { value: 'linux', label: 'Linux' },
];

const VIDEO_ENGINE_OPTIONS: {
  value: Settings['videoPlayerEngine'];
  label: string;
  hint: string;
  icon: typeof MonitorPlay;
}[] = [
  {
    value: 'auto',
    label: 'Auto',
    hint: 'Auto (OS/WebView + in-app fallback) — hardware decode for compatible files, local ffmpeg transcode otherwise.',
    icon: MonitorPlay,
  },
  {
    value: 'mpv',
    label: 'MPV (not yet available)',
    hint: 'Native embedded MPV is not shipped yet; this currently uses the same in-app WebView/transcode fallback as Auto. Future MPV playback will stay inside the SkyFiles window.',
    icon: Film,
  },
  {
    value: 'transcode',
    label: 'Local transcode',
    hint: 'Local transcode — always play through the in-app ffmpeg transcoder.',
    icon: Clapperboard,
  },
];

const USAGE_ROWS: { key: string; label: string; color: string }[] = [
  { key: 'pinned', label: 'Pinned offline', color: 'var(--seg-pinned)' },
  { key: 'hot', label: 'Hot cache', color: 'var(--seg-hot)' },
  { key: 'stream', label: 'Streaming buffers', color: 'var(--seg-stream)' },
  { key: 'thumbs', label: 'Thumbnails', color: 'var(--seg-thumbs)' },
  { key: 'staging', label: 'Staging', color: 'var(--seg-staging)' },
];

export function SettingsPage() {
  const {
    settings,
    stats,
    skin,
    devTools,
    themeMode,
    transparencyOn,
    platformInfo,
    recent,
    mounts,
    accounts,
    setSetting,
    setTheme,
    toggleTransparency,
    previewSkin,
    clearCache,
    copyText,
    openModal,
    navigate,
  } = useApp();
  const [busyKind, setBusyKind] = useState<'thumbnails' | 'content' | 'all' | null>(null);
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  if (!settings || !stats) return <div className="page-scroll" />;

  const limit = stats.cacheLimitBytes || 1;
  const pct = (bytes: number): string => `${Math.min(100, Math.max(0, (bytes / limit) * 100))}%`;
  const usageBytes: Record<string, number> = {
    pinned: stats.pinnedBytes,
    hot: stats.hotBytes,
    stream: stats.streamBytes,
    thumbs: stats.thumbnailBytes,
    staging: stats.stagingBytes,
  };
  const usageCounts: Record<string, string> = {
    pinned: `${pluralize(stats.pinnedCount, 'file')} kept offline`,
    hot: `≤ ${pluralize(settings.hotRetentionDays, 'day')} old`,
    stream: 'range reads in flight',
    thumbs: settings.thumbnailsEnabled ? pluralize(stats.thumbnailCount, 'thumbnail') : 'thumbnails turned off',
    staging: 'pending edits & uploads',
  };
  const overLimit = stats.totalBytes > stats.cacheLimitBytes;
  const contentBytes = stats.hotBytes + stats.streamBytes;
  const hasThumbs = stats.thumbnailBytes > 0;
  const hasContent = contentBytes + stats.stagingBytes > 0;
  const hasAny = stats.totalBytes > 0;

  const runClear = async (kind: 'thumbnails' | 'content' | 'all') => {
    if (busyKind) return;
    setBusyKind(kind);
    await clearCache(kind);
    if (mountedRef.current) setBusyKind(null);
  };

  const commitMountBase = (next: string) => void setSetting({ mountBasePath: next });

  const usageSummary = [
    `Pinned ${formatBytes(stats.pinnedBytes)}`,
    `Hot ${formatBytes(stats.hotBytes)}`,
    `Thumbnails ${formatBytes(stats.thumbnailBytes)}`,
  ].join(' · ');

  return (
    <div className="page-scroll settings-page">
      <div className="page-head">
        <div>
          <h1 className="page-title">Settings</h1>
          <p className="page-sub">Appearance, storage &amp; cache, mounting and local data.</p>
        </div>
      </div>

      <div className="settings-stack">
        {/* ---------------- Appearance ---------------- */}
        <SectionCard
          icon={<Palette size={17} />}
          title="Appearance"
          desc="Theme, transparency and the platform skin used for window chrome."
        >
          <SettingRow title="Theme" desc="Follow this computer’s appearance, or keep SkyFiles light or dark.">
            <div className="seg-control seg-control--wide" role="group" aria-label="Theme">
              {THEME_OPTIONS.map((opt) => {
                const Icon = opt.icon;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    className={cx('seg-btn', themeMode === opt.value && 'is-active')}
                    aria-pressed={themeMode === opt.value}
                    onClick={() => void setTheme(opt.value)}
                  >
                    <Icon size={14} />
                    <span>{opt.label}</span>
                  </button>
                );
              })}
            </div>
          </SettingRow>

          <SettingRow
            title="Transparency effects"
            desc="Blur the desktop backdrop and panels behind glass chrome. Turn off for solid, higher-contrast surfaces."
          >
            <div className="setting-inline">
              <span className={cx('state-chip', transparencyOn && 'is-on')}>{transparencyOn ? 'Glass' : 'Solid'}</span>
              <Toggle checked={transparencyOn} onChange={() => void toggleTransparency()} label="Transparency effects" />
            </div>
          </SettingRow>

          {devTools ? (
            <SettingRow
              title="Platform skin"
              desc="Design-preview switch for reviewers. In the desktop app SkyFiles picks the native skin for this computer automatically."
            >
              <div className="seg-control seg-control--wide" role="group" aria-label="Platform skin">
                {SKIN_OPTIONS.map((opt) => (
                  <button
                    key={opt.value}
                    type="button"
                    className={cx('seg-btn', skin === opt.value && 'is-active')}
                    aria-pressed={skin === opt.value}
                    onClick={() => previewSkin(opt.value)}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>
            </SettingRow>
          ) : null}

          <div className="settings-note">
            <Info size={15} />
            <p>
              {devTools ? (
                <>
                  <strong>{SKIN_LABEL[skin]} skin</strong> — {SKIN_DESCRIPTION[skin]}.{' '}
                </>
              ) : null}
              Animations and transitions are reduced automatically when your system asks for less motion.
            </p>
          </div>
        </SectionCard>

        {/* ---------------- Video playback ---------------- */}
        <SectionCard
          icon={<MonitorPlay size={17} />}
          title="Video playback"
          desc="In-app video player engine and automatic fallback for compatible files."
        >
          <SettingRow
            stack
            title="Video player engine"
            desc="All playback happens inside SkyFiles. Auto uses OS/WebView hardware decode for compatible files and falls back to local ffmpeg transcode in-app. The embedded MPV engine is not bundled yet and will use the native engine where available once it ships. SkyFiles never opens an external player."
          >
            <div className="seg-control seg-control--full video-engine-seg" role="group" aria-label="Video player engine">
              {VIDEO_ENGINE_OPTIONS.map((opt) => {
                const Icon = opt.icon;
                const active = settings.videoPlayerEngine === opt.value;
                return (
                  <button
                    key={opt.value}
                    type="button"
                    className={cx('seg-btn', active && 'is-active')}
                    aria-pressed={active}
                    title={opt.hint}
                    onClick={() => void setSetting({ videoPlayerEngine: opt.value })}
                  >
                    <Icon size={14} />
                    <span>{opt.label}</span>
                    {opt.value === 'auto' ? <span className="seg-reco">Recommended</span> : null}
                  </button>
                );
              })}
            </div>
          </SettingRow>
          <div className="settings-note">
            <MonitorPlay size={15} />
            <p>
              <strong>
                {skin === 'macos'
                  ? 'Detected: AVFoundation + WebKit hardware decode (VideoToolbox) · local ffmpeg transcode ready.'
                  : skin === 'windows'
                    ? 'Detected: Media Foundation + WebView2 hardware decode · local ffmpeg transcode ready.'
                    : 'Detected: GStreamer / WebKitGTK + VA-API hardware decode · local ffmpeg transcode ready.'}
              </strong>{' '}
              {settings.videoPlayerEngine === 'mpv'
                ? 'MPV is not bundled yet — this currently falls back to in-app WebView direct playback or local transcode; playback stays inside this SkyFiles window.'
                : settings.videoPlayerEngine === 'transcode'
                  ? 'Every video plays through the local ffmpeg transcoder inside SkyFiles, even when WebView decode is available.'
                  : 'Compatible H.264/AAC files use the built-in OS/WebView decoder; other formats transcode locally in-app.'}{' '}
              External player windows are never launched by default.
            </p>
          </div>
        </SectionCard>

        {/* ---------------- Storage & Cache ---------------- */}
        <SectionCard
          icon={<Database size={17} />}
          title="Storage & cache"
          desc="Control how much disk space SkyFiles uses for hot cache, offline files and local thumbnails."
        >
          <div className="usage-card">
            <div className="usage-top">
              <div>
                <span className="usage-label">Local cache in use</span>
                <div className="usage-value">
                  {formatBytes(stats.totalBytes)} <span>of {formatBytes(stats.cacheLimitBytes)}</span>
                </div>
              </div>
              <div className="usage-side">
                <span className={cx('usage-badge', overLimit && 'is-over')}>
                  {overLimit ? 'Over limit — evicting oldest hot files' : `${formatBytes(stats.freeBytes)} free on disk`}
                </span>
                <span className="usage-raw">
                  Pinned {formatBytes(stats.pinnedBytes)} · Hot {formatBytes(stats.hotBytes)} · Thumbnails {formatBytes(stats.thumbnailBytes)}
                </span>
              </div>
            </div>
            <div
              className={cx('usage-bar', overLimit && 'is-over')}
              role="img"
              aria-label={`Cache usage: ${usageSummary}`}
              title={usageSummary}
            >
              {USAGE_ROWS.map((row) => (
                <span
                  key={row.key}
                  className="usage-seg"
                  style={{ width: pct(usageBytes[row.key]), background: row.color }}
                />
              ))}
            </div>
            <div className="usage-legend">
              {USAGE_ROWS.map((row) => (
                <div className="legend-item" key={row.key}>
                  <span className="legend-dot" style={{ background: row.color }} />
                  <div className="legend-text">
                    <span className="legend-label">{row.label}</span>
                    <span className="legend-sub">{usageCounts[row.key]}</span>
                  </div>
                  <span className="legend-value">{formatBytes(usageBytes[row.key])}</span>
                </div>
              ))}
            </div>
            <div className="usage-foot">
              <Folder size={13.5} />
              <span>
                Data folder <code>{stats.root}</code>
              </span>
              <button
                type="button"
                className="inline-copy"
                onClick={() => void copyText(stats.root, 'Data folder path')}
                title="Copy data folder path"
              >
                <Copy size={11.5} /> Copy
              </button>
            </div>
          </div>

          <SettingRow
            title="Total cache limit"
            desc="Upper bound for every cached byte. When usage passes this limit the oldest hot-cache files are evicted first."
          >
            <NumberField
              label="Total cache limit in gigabytes"
              value={settings.cacheLimitGB}
              unit="GB"
              min={1}
              max={500}
              onCommit={(v) => void setSetting({ cacheLimitGB: v })}
            />
          </SettingRow>
          <SettingRow
            title="Thumbnail limit"
            desc="One local 720p thumbnail per file is reused by the grid and the inspector. Thumbnails are never uploaded."
          >
            <NumberField
              label="Thumbnail cache limit in megabytes"
              value={settings.thumbnailLimitMB}
              unit="MB"
              min={32}
              max={4096}
              onCommit={(v) => void setSetting({ thumbnailLimitMB: v })}
            />
          </SettingRow>
          <SettingRow
            title="Hot retention"
            desc="Downloaded files stay in the fast cache for this many days after they were last used."
          >
            <NumberField
              label="Hot cache retention in days"
              value={settings.hotRetentionDays}
              unit="days"
              min={1}
              max={365}
              onCommit={(v) => void setSetting({ hotRetentionDays: v })}
            />
          </SettingRow>
          <SettingRow
            title="Minimum free space"
            desc="SkyFiles frees cache early if this disk drops below this margin, even before the cache limit is reached."
          >
            <NumberField
              label="Minimum free disk space in gigabytes"
              value={settings.minFreeSpaceGB}
              unit="GB"
              min={0}
              max={2048}
              onCommit={(v) => void setSetting({ minFreeSpaceGB: v })}
            />
          </SettingRow>
          <SettingRow
            title="Local 720p thumbnails"
            desc="Generate a single local thumbnail per file for the grid and preview pane. Turning this off clears cached thumbnails."
          >
            <Toggle
              checked={settings.thumbnailsEnabled}
              onChange={(v) => void setSetting({ thumbnailsEnabled: v })}
              label="Local 720p thumbnails"
            />
          </SettingRow>

          <div className="maint-block">
            <div className="maint-text">
              <h3>Free up space</h3>
              <p>
                Clearing cached files keeps pinned offline files. <strong>Clear all</strong> also removes pinned files, thumbnails and
                staging data — cloud files are never touched.
              </p>
            </div>
            <div className="maint-actions">
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                disabled={!hasThumbs || Boolean(busyKind)}
                title={hasThumbs ? `Free ${formatBytes(stats.thumbnailBytes)} of local thumbnails` : 'No thumbnails cached'}
                onClick={() => void runClear('thumbnails')}
              >
                {busyKind === 'thumbnails' ? <Loader2 size={14} className="spin" /> : <RefreshCw size={14} />} Clear thumbnails
              </button>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                disabled={!hasContent || Boolean(busyKind)}
                title={hasContent ? 'Free hot cache, streaming buffers and staging data' : 'No cached files to clear'}
                onClick={() => void runClear('content')}
              >
                {busyKind === 'content' ? <Loader2 size={14} className="spin" /> : <Trash2 size={14} />} Clear cached files
              </button>
              <button
                type="button"
                className="btn btn-danger-outline btn-sm"
                disabled={!hasAny || Boolean(busyKind)}
                title={hasAny ? 'Remove every cached byte, including pinned offline files' : 'Cache is already empty'}
                onClick={() => void runClear('all')}
              >
                {busyKind === 'all' ? <Loader2 size={14} className="spin" /> : <Trash2 size={14} />} Clear all
              </button>
            </div>
          </div>
        </SectionCard>

        {/* ---------------- Mounting ---------------- */}
        <SectionCard
          icon={<HardDriveDownload size={17} />}
          title="Mounting"
          desc="Where drives are created, what starts with your computer and how mounts behave in the tray."
        >
          <SettingRow
            title="Mount base path"
            desc="New FUSE mounts are created inside this folder. Existing mounts keep their current location until remounted."
          >
            <TextField
              label="Mount base path"
              value={settings.mountBasePath}
              placeholder="~/SkyFiles"
              mono
              onCommit={commitMountBase}
            />
          </SettingRow>
          <SettingRow
            title="Start SkyFiles at login"
            desc="Launch SkyFiles Engine when you sign in so your mounted drives are ready straight away."
          >
            <Toggle
              checked={settings.startAtLogin}
              onChange={(v) => void setSetting({ startAtLogin: v })}
              label="Start SkyFiles at login"
            />
          </SettingRow>
          <SettingRow
            title="Keep mounts running in the tray"
            desc="Mount-only and tray behavior: closing the window keeps SkyFiles Engine and its mounts alive. Quit from the tray icon to stop them."
          >
            <Toggle
              checked={settings.mountOnlyTray}
              onChange={(v) => void setSetting({ mountOnlyTray: v })}
              label="Keep mounts running in the tray"
            />
          </SettingRow>
          <div className="settings-note">
            <Info size={15} />
            <p>
              Mounts keep running in the tray after you close the window. SkyFiles Engine (<code>skyfilesd</code>) serves them. FUSE mounts
              need WinFsp on Windows or macFUSE on macOS; WebDAV fallback works without kernel drivers.
            </p>
          </div>
          <div className="settings-inline-stats">
            <span>
              <HardDrive size={13} /> {pluralize(mounts.length, 'active mount')}
            </span>
            <span>
              <ShieldCheck size={13} /> {pluralize(accounts.length, 'connected cloud')}
            </span>
            <span>
              <RefreshCw size={13} /> {recent.length > 0 ? `Last activity ${formatDateTime(recent[0]?.entry.at)}` : 'No recent activity'}
            </span>
            <button type="button" className="link-btn" onClick={() => navigate({ view: 'mounts' as ViewName, accountId: null, path: '/' })}>
              Open Mounts
            </button>
          </div>
        </SectionCard>

        {/* ---------------- About ---------------- */}
        <section className="settings-card about-card" aria-label="About SkyFiles">
          <div className="about-top">
            <LogoMark size={46} />
            <div className="about-title">
              <div className="about-name-row">
                <h2>SkyFiles</h2>
                <span className="version-pill">v0.1.0</span>
              </div>
              <p>Every cloud, one sky.</p>
            </div>
            <span className="about-made">© 2026 fried0onion</span>
          </div>
          <dl className="about-grid">
            <div>
              <dt>Version</dt>
              <dd>0.1.0 · browser preview</dd>
            </div>
            <div>
              <dt>Platform skin</dt>
              <dd>
                {SKIN_LABEL[skin]}
                {platformInfo?.osVersion ? ` · ${platformInfo.osVersion}` : ''}
                {platformInfo?.material ? ` · ${platformInfo.material}` : ''}
              </dd>
            </div>
            <div>
              <dt>Backend</dt>
              <dd>In-memory mock · no credentials stored</dd>
            </div>
            <div>
              <dt>Author</dt>
              <dd>fried0onion</dd>
            </div>
          </dl>
        </section>

        {/* ---------------- Danger zone ---------------- */}
        <SectionCard
          icon={<AlertTriangle size={17} />}
          title="Danger zone"
          desc="Remove local data and uninstall SkyFiles from this computer."
          danger
        >
          <div className="danger-row">
            <div className="danger-text">
              <h3>Remove local data / Uninstall SkyFiles…</h3>
              <p>
                Deletes cached and pinned offline files, thumbnails, connected accounts and their saved credentials, mounts and settings
                from this computer. Your files in Google Drive, Dropbox, OneDrive, S3 and WebDAV stay exactly where they are. Shared
                components such as WinFsp and macFUSE are left untouched.
              </p>
              <div className="danger-chips">
                <span>
                  <Check size={12} /> Cache &amp; offline files
                </span>
                <span>
                  <Check size={12} /> Credentials &amp; accounts
                </span>
                <span>
                  <Check size={12} /> Mounts &amp; settings
                </span>
                <span className="chip-safe">Leaves WinFsp / macFUSE intact</span>
              </div>
            </div>
            <div className="danger-action">
              <button type="button" className="btn btn-danger" onClick={() => openModal({ type: 'uninstall' })}>
                <Trash2 size={15} /> Remove local data / Uninstall SkyFiles…
              </button>
            </div>
          </div>
        </SectionCard>
      </div>
    </div>
  );
}
