/**
 * In-memory SkyFiles mock backend.
 *
 * Everything lives in this module for the lifetime of the tab: no network, no
 * persisted credentials, no real file I/O. The shape of every method follows
 * `SkyApi` in `src/api.ts` so the Wails adapter can replace it one method at a
 * time.
 */
import {
  ApiError,
  baseName,
  joinPath,
  parentPath,
  unifiedPath,
  type Account,
  type AddAccountRequest,
  type CacheStats,
  type ClearCacheRequest,
  type CreateFolderRequest,
  type CreateMountRequest,
  type DownloadResult,
  type FileFlagRequest,
  type FileRef,
  type ListDirRequest,
  type ListDirResult,
  type MountConfig,
  type MountMode,
  type OpenWithApp,
  type MountRecord,
  type MountSuggestion,
  type OpenResult,
  type PlatformInfo,
  type ProviderSpec,
  type RecentEntry,
  type RecentItem,
  type RemoteFile,
  type RenameFileRequest,
  type ResolvedTheme,
  type SearchRequest,
  type Settings,
  type Skin,
  type SkyApi,
  type ThemeMode,
  type TransferRecord,
  type TransferSummary,
  type UploadFilesRequest,
} from '../api';
import {
  DEFAULT_SETTINGS,
  GB,
  KB,
  MB,
  PROVIDER_SPECS,
  SEED_ACCOUNTS,
  SEED_MOUNTS,
  SEED_MOUNT_CONFIGS,
  SEED_RECENT,
  SECRET_FIELD_KEYS,
  createSeedCacheStats,
  createSeedFiles,
  createSeedTransfers,
  dataRootFor,
  inferFileMeta,
  videoPlaybackFor,
} from './data';

/* ------------------------------------------------------------------ */
/* Environment helpers                                                 */
/* ------------------------------------------------------------------ */

interface MockState {
  settings: Settings;
  accounts: Account[];
  files: RemoteFile[];
  recent: RecentEntry[];
  mounts: MountRecord[];
  mountConfigs: MountConfig[];
  transfers: TransferRecord[];
  /** Nominal speed per active transfer so jitter never compounds across ticks. */
  transferSpeeds: Record<string, number>;
  transferLastTick: number;
  stats: CacheStats;
  platform: PlatformInfo;
  seq: number;
}

const ACTIVE_TRANSFER_RANK: Record<TransferRecord['status'], number> = {
  running: 0,
  verifying: 1,
  queued: 2,
  paused: 3,
  completed: 99,
  failed: 99,
  canceled: 99,
};

function isActiveTransfer(t: TransferRecord): boolean {
  return ACTIVE_TRANSFER_RANK[t.status] < 99;
}

function hashStr(value: string): number {
  let h = 2166136261;
  for (let i = 0; i < value.length; i += 1) {
    h ^= value.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

function demoSha256(seed: string): string {
  const input = seed || 'skyfiles';
  let chunks = '';
  let h = 2166136261;
  for (let i = 0; chunks.length < 64; i += 1) {
    h ^= input.charCodeAt(i % input.length) + i * 131;
    h = Math.imul(h, 16777619) >>> 0;
    chunks += h.toString(16).padStart(8, '0');
  }
  return chunks.slice(0, 64);
}

function detectPlatform(): PlatformInfo {
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent || '' : '';
  let os = 'Linux';
  let skin: Skin = 'linux';
  let material = 'fluent';
  let osVersion = 'Linux · Wayland';
  if (/Mac/i.test(ua)) {
    os = 'macOS';
    skin = 'macos';
    material = 'liquid-glass';
    osVersion = 'macOS 15 · Sequoia';
  } else if (/Win/i.test(ua)) {
    os = 'windows';
    skin = 'windows';
    material = 'mica';
    osVersion = 'Windows 11 · 24H2';
  }
  return { os, skin, material, osVersion };
}

interface UiPrefs {
  platform?: Skin;
  theme?: ThemeMode;
  transparency?: boolean;
}

function readUiPrefs(): UiPrefs {
  try {
    const raw = localStorage.getItem('skyfiles.ui.v1');
    if (!raw) return {};
    const parsed = JSON.parse(raw) as UiPrefs;
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
}

function createInitialState(): MockState {
  const platform = detectPlatform();
  const prefs = readUiPrefs();
  const theme: ThemeMode =
    prefs.theme === 'light' || prefs.theme === 'dark' || prefs.theme === 'system'
      ? prefs.theme
      : 'system';
  const settings: Settings = {
    ...DEFAULT_SETTINGS,
    theme,
    reduceTransparency: typeof prefs.transparency === 'boolean' ? !prefs.transparency : false,
  };
  const stats = createSeedCacheStats(dataRootFor(platform.os));
  const now = Date.now();
  const transfers = createSeedTransfers(now);
  const transferSpeeds: Record<string, number> = {};
  for (const t of transfers) {
    if (t.status === 'running') transferSpeeds[t.id] = t.bytesPerSecond;
  }
  return {
    settings,
    accounts: SEED_ACCOUNTS.map((a) => ({ ...a, config: { ...a.config } })),
    files: createSeedFiles(),
    recent: SEED_RECENT.map((r) => ({ ...r })),
    mounts: SEED_MOUNTS.map((m) => ({ ...m })),
    mountConfigs: SEED_MOUNT_CONFIGS.map((c) => ({ ...c })),
    transfers,
    transferSpeeds,
    transferLastTick: now,
    stats,
    platform,
    seq: 100,
  };
}

/* ------------------------------------------------------------------ */
/* Small utilities                                                     */
/* ------------------------------------------------------------------ */

const sleep = (ms: number): Promise<void> => new Promise((resolve) => setTimeout(resolve, ms));
const latency = (min = 90, max = 170): Promise<void> =>
  sleep(Math.round(min + Math.random() * (max - min)));

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function normPath(p: string): string {
  let out = (p || '/').replace(/\\/g, '/').trim();
  if (!out.startsWith('/')) out = `/${out}`;
  out = out.replace(/\/{2,}/g, '/');
  if (out.length > 1) out = out.replace(/\/+$/, '');
  return out || '/';
}

function slugify(value: string): string {
  return (
    value
      .normalize('NFKD')
      .replace(/[\u0300-\u036f]/g, '')
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '') || 'cloud'
  );
}

const INVALID_NAME = /[\\/:*?"<>|\u0000-\u001f]/;

function validateName(name: string, what = 'name'): string {
  const clean = name.trim();
  if (!clean) throw new ApiError('validation', `Please enter a ${what}.`);
  if (clean === '.' || clean === '..') throw new ApiError('validation', `“${clean}” is not a valid ${what}.`);
  if (INVALID_NAME.test(clean)) {
    throw new ApiError('validation', 'Names can’t contain \\ / : * ? " < > | or control characters.');
  }
  if (clean.length > 160) throw new ApiError('validation', 'That name is too long.');
  return clean;
}

function isValidTheme(v: unknown): v is ThemeMode {
  return v === 'system' || v === 'light' || v === 'dark';
}

/* ------------------------------------------------------------------ */
/* The mock API                                                        */
/* ------------------------------------------------------------------ */

export class MockSkyApi implements SkyApi {
  readonly kind = 'mock' as const;
  private state: MockState = createInitialState();

  /* ------------------------ internal helpers ----------------------- */

  private account(id: string): Account {
    const acc = this.state.accounts.find((a) => a.id === id);
    if (!acc) throw new ApiError('not-found', 'That cloud account no longer exists.');
    return acc;
  }

  private find(accountId: string, path: string): RemoteFile {
    const p = normPath(path);
    const file = this.state.files.find((f) => f.accountId === accountId && f.path === p);
    if (!file) throw new ApiError('not-found', `“${baseName(p) || 'Item'}” could not be found. It may have been moved or deleted.`);
    return file;
  }

  private findIndex(accountId: string, path: string): number {
    const p = normPath(path);
    const idx = this.state.files.findIndex((f) => f.accountId === accountId && f.path === p);
    if (idx < 0) throw new ApiError('not-found', `“${baseName(p) || 'Item'}” could not be found.`);
    return idx;
  }

  private children(accountId: string, dir: string): RemoteFile[] {
    const parent = normPath(dir);
    return this.state.files.filter(
      (f) => f.accountId === accountId && parentPath(f.path) === parent && f.path !== parent,
    );
  }

  /** Attach computed folder summaries and return a detached copy. */
  private decorate(file: RemoteFile): RemoteFile {
    const copy = clone(file);
    if (copy.isDir) {
      const kids = this.children(copy.accountId, copy.path);
      const bytes = kids.reduce((sum, k) => sum + (k.isDir ? 0 : k.size), 0);
      const parts = [`${kids.length} ${kids.length === 1 ? 'item' : 'items'}`];
      if (bytes > 0) parts.push(formatBytesShort(bytes));
      copy.preview = { art: 'folder', ...copy.preview, summary: parts.join(' · ') };
    }
    return copy;
  }

  /** A folder is treated as locked while any direct child holds an open lease. */
  private folderLock(accountId: string, dir: string): RemoteFile | null {
    const locked = this.children(accountId, dir).find((f) => f.lock);
    return locked ?? null;
  }

  private assertFolderWritable(accountId: string, dir: string, verb: string): void {
    const locked = this.folderLock(accountId, dir);
    if (!locked) return;
    throw new ApiError(
      'locked',
      `“${locked.name}” is open in another app, so ${verb} is paused in this folder until it closes.`,
    );
  }

  private assertUnlocked(file: RemoteFile, verb: string): void {
    if (!file.lock) return;
    if (file.lock.mode === 'read') {
      throw new ApiError(
        'locked',
        `“${file.name}” is opened in a mounted drive — read only. ${verb} is unavailable until the drive releases it.`,
      );
    }
    throw new ApiError(
      'locked',
      `“${file.name}” is being edited in SkyFiles. Finish editing before you ${verb.toLowerCase()} it.`,
    );
  }

  private uniqueName(accountId: string, dir: string, wanted: string): string {
    const existing = new Set(this.children(accountId, dir).map((f) => f.name.toLowerCase()));
    if (!existing.has(wanted.toLowerCase())) return wanted;
    const dot = wanted.lastIndexOf('.');
    const stem = dot > 0 ? wanted.slice(0, dot) : wanted;
    const ext = dot > 0 ? wanted.slice(dot) : '';
    for (let i = 2; i < 1000; i += 1) {
      const candidate = `${stem} (${i})${ext}`;
      if (!existing.has(candidate.toLowerCase())) return candidate;
    }
    return `${stem} (${Date.now()})${ext}`;
  }

  private recalcStats(): void {
    const s = this.state.stats;
    const st = this.state.settings;
    s.cacheLimitBytes = GB(st.cacheLimitGB);
    s.thumbnailLimitBytes = MB(st.thumbnailLimitMB);
    s.contentBytes = s.hotBytes + s.pinnedBytes + s.streamBytes;
    s.totalBytes = s.contentBytes + s.thumbnailBytes + s.stagingBytes;
  }

  private pushRecent(entry: Omit<RecentEntry, 'at'>): void {
    this.state.recent = [
      { ...entry, at: new Date().toISOString() },
      ...this.state.recent.filter((r) => !(r.accountId === entry.accountId && r.path === entry.path)),
    ].slice(0, 30);
  }

  private recentFor(file: RemoteFile, action: string): void {
    const acc = this.state.accounts.find((a) => a.id === file.accountId);
    if (!acc) return;
    const copy = { ...file, accountName: acc.alias };
    this.pushRecent({
      path: unifiedPath(copy),
      accountId: file.accountId,
      name: file.name,
      action,
    });
  }

  private mountSuggestionInternal(req: CreateMountRequest): MountSuggestion {
    const mode: MountMode = req.mode === 'auto' ? 'auto' : req.mode;
    let folderName: string;
    if (req.scope === 'all') {
      folderName = 'All Clouds';
    } else {
      const acc = this.account(req.scope);
      folderName = acc.name;
    }
    const resolvedMode = mode === 'webdav' ? 'webdav' : 'fuse';
    if (resolvedMode === 'webdav') {
      const slug = req.scope === 'all' ? 'all-clouds' : slugify(folderName);
      return {
        location: `http://127.0.0.1:7420/dav/${slug}/`,
        resolvedMode,
        kind: 'url',
        hint: 'No kernel driver needed. Sign in as “skyfiles” with the access token generated by SkyFiles Engine.',
      };
    }
    const base = (this.state.settings.mountBasePath || '~/SkyFiles').replace(/[\\/]+$/, '');
    return {
      location: `${base}/${folderName}`,
      resolvedMode,
      kind: 'path',
      hint: 'Requires WinFsp on Windows or macFUSE on macOS. Linux uses the kernel FUSE driver.',
    };
  }

  /* ----------------------------- transfers ------------------------- */

  private recordCompletedTransfer(input: {
    kind: TransferRecord['kind'];
    accountId: string;
    accountName: string;
    remotePath?: string;
    name: string;
    localPath?: string;
    totalBytes: number;
    protocol: string;
    startedAt: number;
    verification?: string;
  }): void {
    const now = Date.now();
    const bytes = Math.max(0, Math.round(input.totalBytes || 0));
    const elapsed = Math.max(0.25, (now - input.startedAt) / 1000);
    const iso = new Date(now).toISOString();
    this.state.seq += 1;
    const record: TransferRecord = {
      id: `tr-local-${this.state.seq}`,
      kind: input.kind,
      accountId: input.accountId,
      accountName: input.accountName,
      remotePath: input.remotePath,
      name: input.name,
      localPath: input.localPath,
      totalBytes: bytes,
      transferredBytes: bytes,
      bytesPerSecond: bytes > 0 ? Math.round(bytes / elapsed) : 0,
      protocol: input.protocol,
      status: 'completed',
      verified: true,
      sha256: demoSha256(`${input.kind}:${input.accountId}:${input.remotePath ?? input.name}:${now}`),
      verification: input.verification ?? 'SHA-256 verified',
      startedAt: new Date(input.startedAt).toISOString(),
      updatedAt: iso,
      finishedAt: iso,
    };
    this.state.transfers = [record, ...this.state.transfers];
  }

  /** Advance animated demo transfers using elapsed wall-clock time. */
  private tickTransfers(nowMs = Date.now()): void {
    const last = this.state.transferLastTick || nowMs;
    const elapsed = Math.max(0, (nowMs - last) / 1000);
    const nowIso = new Date(nowMs).toISOString();
    for (const t of this.state.transfers) {
      if (t.status === 'running') {
        const base = this.state.transferSpeeds[t.id] ?? t.bytesPerSecond;
        const phase = hashStr(t.id) % 100;
        const jitter = 1 + 0.08 * Math.sin((nowMs / 1000 + phase) * 0.7);
        t.bytesPerSecond = Math.max(1, Math.round(base * jitter));
        if (elapsed > 0) {
          t.transferredBytes = Math.min(
            t.totalBytes,
            Math.round(t.transferredBytes + t.bytesPerSecond * elapsed),
          );
        }
        t.updatedAt = nowIso;
        if (t.transferredBytes >= t.totalBytes) {
          t.transferredBytes = t.totalBytes;
          t.status = 'verifying';
          t.bytesPerSecond = 0;
          t.updatedAt = nowIso;
        }
      } else if (t.status === 'verifying') {
        if (nowMs - Date.parse(t.updatedAt || nowIso) >= 650) {
          t.status = 'completed';
          t.bytesPerSecond = 0;
          t.verified = true;
          t.sha256 = t.sha256 ?? demoSha256(`${t.kind}:${t.id}`);
          t.verification = t.verification ?? 'SHA-256 verified';
          t.finishedAt = nowIso;
          t.updatedAt = nowIso;
        }
      }
    }
    this.state.transferLastTick = nowMs;
  }

  /* ------------------------------ platform ------------------------- */

  async getPlatformInfo(): Promise<PlatformInfo> {
    return clone(this.state.platform);
  }

  /* ------------------------------ settings ------------------------- */

  async getSettings(): Promise<Settings> {
    return clone(this.state.settings);
  }

  async updateSettings(patch: Partial<Settings>): Promise<Settings> {
    const next: Settings = { ...this.state.settings, ...patch };
    if (!isValidTheme(next.theme)) next.theme = 'system';
    next.videoPlayerEngine =
      next.videoPlayerEngine === 'mpv' || next.videoPlayerEngine === 'transcode'
        ? next.videoPlayerEngine
        : 'auto';
    next.reduceTransparency = Boolean(next.reduceTransparency);
    next.thumbnailsEnabled = Boolean(next.thumbnailsEnabled);
    next.startAtLogin = Boolean(next.startAtLogin);
    next.mountOnlyTray = Boolean(next.mountOnlyTray);
    next.cacheLimitGB = clampNumber(next.cacheLimitGB, 1, 500, 10);
    next.thumbnailLimitMB = clampNumber(next.thumbnailLimitMB, 32, 4096, 256);
    next.hotRetentionDays = clampNumber(next.hotRetentionDays, 1, 365, 14);
    next.minFreeSpaceGB = clampNumber(next.minFreeSpaceGB, 0, 2048, 10);
    if (typeof next.mountBasePath !== 'string' || !next.mountBasePath.trim()) {
      next.mountBasePath = '~/SkyFiles';
    }

    // Turning thumbnails off clears the local thumbnail cache; turning them
    // back on lets the daemon start generating 720p previews again.
    const wasEnabled = this.state.settings.thumbnailsEnabled;
    const s = this.state.stats;
    if (wasEnabled && !next.thumbnailsEnabled) {
      s.thumbnailBytes = 0;
      s.thumbnailCount = 0;
    } else if (!wasEnabled && next.thumbnailsEnabled && s.thumbnailBytes === 0) {
      s.thumbnailBytes = MB(186);
      s.thumbnailCount = 1428;
    }

    this.state.settings = next;
    this.recalcStats();
    return clone(next);
  }

  /* ------------------------------ accounts ------------------------- */

  async listProviders(): Promise<ProviderSpec[]> {
    return clone(PROVIDER_SPECS);
  }

  async listAccounts(): Promise<Account[]> {
    return clone(this.state.accounts);
  }

  async addAccount(req: AddAccountRequest): Promise<Account> {
    await sleep(700);
    const spec = PROVIDER_SPECS.find((p) => p.id === req.provider);
    if (!spec) throw new ApiError('not-found', 'Unknown cloud provider.');
    const name = validateName(req.name, 'account name');
    if (this.state.accounts.some((a) => a.alias.toLowerCase() === name.toLowerCase())) {
      throw new ApiError('exists', `An account named “${name}” already exists. Choose a different display name.`);
    }
    const fields = req.fields ?? {};
    for (const field of spec.fields) {
      if (field.required && !String(fields[field.key] ?? '').trim()) {
        throw new ApiError('validation', `${field.label} is required.`);
      }
    }

    // Only non-secret config is kept — and only in memory for this demo.
    const config: Record<string, string> = {};
    for (const field of spec.fields) {
      if (field.type === 'info' || field.secret || SECRET_FIELD_KEYS.has(field.key)) continue;
      const raw = String(fields[field.key] ?? '').trim();
      if (raw) config[field.key] = raw;
    }

    this.state.seq += 1;
    const id = `acc-${spec.id}-${this.state.seq}`;
    const account: Account = {
      id,
      provider: spec.id,
      name,
      alias: name,
      config,
      createdAt: new Date().toISOString(),
    };
    this.state.accounts.push(account);
    this.seedNewAccountFiles(account, spec);
    return clone(account);
  }

  /** Give freshly connected clouds a small, believable starting tree. */
  private seedNewAccountFiles(account: Account, spec: ProviderSpec): void {
    const base = { accountId: account.id, accountName: account.alias, provider: account.provider };
    const now = new Date().toISOString();
    const mkDir = (path: string): RemoteFile => ({
      ...base,
      name: baseName(path),
      path,
      isDir: true,
      size: 0,
      modifiedAt: now,
      createdAt: now,
      kind: 'Folder',
      favorite: false,
      pinned: false,
      lock: null,
      preview: { art: 'folder' },
    });
    const mkFile = (
      path: string,
      size: number,
      preview: RemoteFile['preview'],
      extra: Partial<RemoteFile> = {},
    ): RemoteFile => {
      const inferred = inferFileMeta(baseName(path));
      return {
        ...base,
        name: baseName(path),
        path,
        isDir: false,
        size,
        modifiedAt: now,
        createdAt: now,
        kind: inferred.kind,
        mimeType: inferred.mime,
        favorite: false,
        pinned: false,
        lock: null,
        preview: { art: inferred.art, preset: inferred.preset, ...preview },
        ...(inferred.art === 'video'
          ? { mediaUrl: '', playback: videoPlaybackFor(baseName(path), path) }
          : {}),
        ...extra,
      };
    };

    const guided = `# Getting started with ${account.name}

SkyFiles connected this ${spec.name} account and will now hydrate files on demand.

- Browse folders without downloading the whole cloud
- Pin files to keep them available offline
- Double-click a file to preview it, or open it in its native app

_This is sample content created by the browser demo. No data left this tab._
`;

    const files: RemoteFile[] = [
      mkDir('/Documents'),
      mkDir('/Photos'),
      mkFile('/Documents/Getting Started.md', KB(9), { art: 'text', preset: 'md', text: guided }),
      mkFile('/Documents/Welcome Packet.pdf', KB(420), { art: 'document', preset: 'brief', pages: 4 }),
    ];
    if (account.provider === 'demo') {
      files.push(
        mkDir('/Projects'),
        mkFile('/Documents/Q1 Goals.pdf', MB(1.1), { art: 'document', preset: 'roadmap', pages: 8 }),
        mkFile('/Photos/demo-landscape.jpg', MB(2.6), { art: 'image', preset: 'scenic' }),
        mkFile('/Projects/hello.txt', KB(2), {
          art: 'text',
          preset: 'txt',
          text: 'Hello from the Demo cloud.\n\nTry pinning this file, renaming it, or mounting the account from the Mounts page.\n',
        }),
      );
    }
    this.state.files.push(...files);
  }

  async removeAccount(req: { accountId: string }): Promise<void> {
    await sleep(350);
    const acc = this.account(req.accountId);
    this.state.accounts = this.state.accounts.filter((a) => a.id !== acc.id);
    this.state.files = this.state.files.filter((f) => f.accountId !== acc.id);
    this.state.recent = this.state.recent.filter((r) => r.accountId !== acc.id);
    this.state.mounts = this.state.mounts.filter((m) => m.scope !== acc.id);
    this.state.mountConfigs = this.state.mountConfigs.filter((c) => c.scope !== acc.id);
  }

  /* -------------------------------- files -------------------------- */

  async listDir(req: ListDirRequest): Promise<ListDirResult> {
    await latency(110, 200);
    const acc = this.account(req.accountId);
    const path = normPath(req.path);
    let folder: RemoteFile | null = null;
    if (path !== '/') {
      const dir = this.find(acc.id, path);
      if (!dir.isDir) throw new ApiError('validation', 'Not a folder.');
      folder = this.decorate(dir);
    }
    const entries = this.children(acc.id, path).map((f) => this.decorate(f));
    return { accountId: acc.id, path, entries, folder };
  }

  async searchFiles(req: SearchRequest): Promise<RemoteFile[]> {
    await latency(140, 240);
    const q = (req.query || '').trim().toLowerCase();
    if (!q) return [];
    if (req.accountId) this.account(req.accountId);
    const limit = req.limit && req.limit > 0 ? req.limit : 60;
    const scored: { file: RemoteFile; score: number }[] = [];
    for (const file of this.state.files) {
      if (req.accountId && file.accountId !== req.accountId) continue;
      const name = file.name.toLowerCase();
      const idx = name.indexOf(q);
      if (idx < 0) continue;
      let score = idx === 0 ? 0 : 2;
      if (file.isDir) score += 0.5;
      if (file.favorite) score -= 0.25;
      scored.push({ file, score });
    }
    scored.sort((a, b) => a.score - b.score || a.file.name.localeCompare(b.file.name));
    return scored.slice(0, limit).map((s) => this.decorate(s.file));
  }

  async listFavorites(): Promise<RemoteFile[]> {
    const favs = this.state.files.filter((f) => f.favorite);
    favs.sort((a, b) => (b.modifiedAt ?? '').localeCompare(a.modifiedAt ?? ''));
    return favs.map((f) => this.decorate(f));
  }

  async listRecent(): Promise<RecentItem[]> {
    const items: RecentItem[] = this.state.recent.slice(0, 30).map((entry) => {
      const acc = this.state.accounts.find((a) => a.id === entry.accountId);
      let file: RemoteFile | null = null;
      if (acc) {
        const unified = unifiedPath({ accountName: acc.alias, path: '/' });
        const remote =
          entry.path === unified ? '/' : normPath(entry.path.slice(unified.length) || '/');
        const found = this.state.files.find((f) => f.accountId === acc.id && f.path === remote);
        file = found ? this.decorate(found) : null;
      }
      return { entry: clone(entry), file };
    });
    return items;
  }

  async clearRecent(): Promise<void> {
    await latency(90, 160);
    this.state.recent = [];
  }

  async createFolder(req: CreateFolderRequest): Promise<RemoteFile> {
    await latency(260, 420);
    const acc = this.account(req.accountId);
    const parent = normPath(req.parentPath);
    if (parent !== '/') {
      const dir = this.find(acc.id, parent);
      if (!dir.isDir) throw new ApiError('validation', 'Files can’t contain folders.');
    }
    this.assertFolderWritable(acc.id, parent, 'creating folders');
    const name = validateName(req.name, 'folder name');
    const path = joinPath(parent, name);
    if (this.state.files.some((f) => f.accountId === acc.id && f.path === path)) {
      throw new ApiError('exists', `A folder or file named “${name}” already exists here.`);
    }
    const now = new Date().toISOString();
    const folder: RemoteFile = {
      name,
      path,
      isDir: true,
      size: 0,
      modifiedAt: now,
      createdAt: now,
      kind: 'Folder',
      accountId: acc.id,
      accountName: acc.alias,
      provider: acc.provider,
      favorite: false,
      pinned: false,
      lock: null,
      preview: { art: 'folder' },
    };
    this.state.files.push(folder);
    this.recentFor(folder, 'created');
    return this.decorate(folder);
  }

  async renameFile(req: RenameFileRequest): Promise<RemoteFile> {
    await latency(280, 440);
    const acc = this.account(req.accountId);
    const idx = this.findIndex(acc.id, req.path);
    const file = this.state.files[idx];
    this.assertUnlocked(file, 'Renaming');
    this.assertFolderWritable(acc.id, parentPath(file.path), 'renaming');
    const name = validateName(req.newName, 'name');
    const parent = parentPath(file.path);
    const newPath = joinPath(parent, name);
    if (newPath === file.path) return this.decorate(file);
    if (this.state.files.some((f) => f.accountId === acc.id && f.path === newPath)) {
      throw new ApiError('exists', `Something named “${name}” already exists in this folder.`);
    }
    const oldPath = file.path;
    const wasDir = file.isDir;
    file.name = name;
    file.path = newPath;
    file.modifiedAt = new Date().toISOString();
    if (wasDir) {
      for (const f of this.state.files) {
        if (f.accountId === acc.id && f.path.startsWith(`${oldPath}/`)) {
          f.path = `${newPath}${f.path.slice(oldPath.length)}`;
        }
      }
    }
    // Keep recent history pointing at the renamed item.
    const oldUnified = unifiedPath({ accountName: acc.alias, path: oldPath });
    const newUnified = unifiedPath({ accountName: acc.alias, path: newPath });
    for (const entry of this.state.recent) {
      if (entry.accountId !== acc.id) continue;
      if (entry.path === oldUnified || entry.path.startsWith(`${oldUnified}/`)) {
        entry.path = newUnified + entry.path.slice(oldUnified.length);
        if (entry.path === newUnified) entry.name = name;
      }
    }
    return this.decorate(this.state.files[idx]);
  }

  async deleteFile(req: FileRef): Promise<void> {
    await latency(320, 480);
    const acc = this.account(req.accountId);
    const idx = this.findIndex(acc.id, req.path);
    const file = this.state.files[idx];
    this.assertUnlocked(file, 'Deleting');
    this.assertFolderWritable(acc.id, parentPath(file.path), 'deleting');
    const prefix = `${file.path}/`;
    if (file.isDir) {
      const lockedChild = this.state.files.find(
        (f) => f.accountId === acc.id && f.path.startsWith(prefix) && f.lock,
      );
      if (lockedChild) {
        throw new ApiError(
          'locked',
          `“${file.name}” contains “${lockedChild.name}”, which is open in another app. Close it before deleting the folder.`,
        );
      }
    }
    const removed = this.state.files.filter(
      (f) => f.accountId === acc.id && (f.path === file.path || f.path.startsWith(prefix)),
    );
    this.state.files = this.state.files.filter((f) => !removed.includes(f));
    const removedUnified = new Set(
      removed.map((f) => unifiedPath({ accountName: acc.alias, path: f.path })),
    );
    this.state.recent = this.state.recent.filter(
      (r) => !(r.accountId === acc.id && removedUnified.has(r.path)),
    );
  }

  async uploadFiles(req: UploadFilesRequest): Promise<RemoteFile[]> {
    const startedAt = Date.now();
    await sleep(760);
    const acc = this.account(req.accountId);
    const parent = normPath(req.parentPath);
    if (parent !== '/') {
      const dir = this.find(acc.id, parent);
      if (!dir.isDir) throw new ApiError('validation', 'Files can’t contain uploads.');
    }
    this.assertFolderWritable(acc.id, parent, 'uploading');
    if (!req.files.length) throw new ApiError('validation', 'Choose at least one file to upload.');
    const now = new Date().toISOString();
    const created: RemoteFile[] = [];
    for (const meta of req.files) {
      const safe = validateName(meta.name, 'file name');
      const name = this.uniqueName(acc.id, parent, safe);
      const inferred = inferFileMeta(name);
      const filePath = joinPath(parent, name);
      const file: RemoteFile = {
        name,
        path: filePath,
        isDir: false,
        size: Math.max(0, Math.round(meta.size || 0)),
        modifiedAt: now,
        createdAt: now,
        kind: inferred.kind,
        mimeType: meta.type || inferred.mime,
        accountId: acc.id,
        accountName: acc.alias,
        provider: acc.provider,
        favorite: false,
        pinned: false,
        lock: null,
        preview: { art: inferred.art, preset: inferred.preset },
        ...(inferred.art === 'video'
          ? { mediaUrl: '', playback: videoPlaybackFor(name, filePath) }
          : {}),
      };
      this.state.files.push(file);
      created.push(file);
    }
    for (const file of created.slice(0, 8)) this.recentFor(file, 'uploaded');
    for (const file of created) {
      this.recordCompletedTransfer({
        kind: 'upload',
        accountId: acc.id,
        accountName: acc.alias,
        remotePath: file.path,
        name: file.name,
        totalBytes: file.size,
        protocol: file.size > MB(16) ? 'Multipart' : 'Resumable',
        startedAt,
        verification: 'SHA-256 verified · upload checksum',
      });
    }
    return created.map((f) => this.decorate(f));
  }

  async setPinned(req: FileFlagRequest): Promise<RemoteFile> {
    const startedAt = Date.now();
    await sleep(req.pinned ? 480 : 240);
    const acc = this.account(req.accountId);
    const idx = this.findIndex(acc.id, req.path);
    const file = this.state.files[idx];
    if (file.isDir) throw new ApiError('validation', 'Folders can’t be pinned yet — pin the files inside instead.');
    const next = req.pinned ?? !file.pinned;
    if (next && file.size > GB(4.5) && !file.pinned) {
      throw new ApiError(
        'too-large',
        `“${file.name}” is larger than the 4 GB offline limit for a single file. It stays available on demand.`,
      );
    }
    const wasPinned = Boolean(file.pinned);
    file.pinned = next;
    const s = this.state.stats;
    if (next) {
      s.pinnedBytes += file.size;
      s.pinnedCount += 1;
    } else {
      s.pinnedBytes = Math.max(0, s.pinnedBytes - file.size);
      s.pinnedCount = Math.max(0, s.pinnedCount - 1);
    }
    if (next && !wasPinned) {
      this.recordCompletedTransfer({
        kind: 'download',
        accountId: acc.id,
        accountName: acc.alias,
        remotePath: file.path,
        name: file.name,
        localPath: `Offline cache · ${file.name}`,
        totalBytes: file.size,
        protocol: 'Range',
        startedAt,
        verification: 'SHA-256 verified · offline cache',
      });
    }
    this.recalcStats();
    return this.decorate(file);
  }

  async setFavorite(req: FileFlagRequest): Promise<RemoteFile> {
    await latency(80, 150);
    const acc = this.account(req.accountId);
    const idx = this.findIndex(acc.id, req.path);
    const file = this.state.files[idx];
    file.favorite = req.favorite ?? !file.favorite;
    return this.decorate(file);
  }

  async downloadFile(req: FileRef): Promise<DownloadResult> {
    const startedAt = Date.now();
    await sleep(520);
    const acc = this.account(req.accountId);
    const file = this.find(acc.id, req.path);
    if (file.isDir) throw new ApiError('validation', 'Folders can’t be downloaded as a single file yet.');
    this.recentFor(file, 'downloaded');
    this.recordCompletedTransfer({
      kind: 'download',
      accountId: acc.id,
      accountName: acc.alias,
      remotePath: file.path,
      name: file.name,
      localPath: `~/Downloads/${file.name}`,
      totalBytes: file.size,
      protocol: file.size > MB(16) ? 'Range' : 'Resumable',
      startedAt,
    });
    return { fileName: file.name, size: file.size, simulated: true };
  }

  async readFileData(req: FileRef): Promise<{ data: string; mimeType: string; size: number }> {
    await latency(60, 120);
    const acc = this.account(req.accountId);
    const file = this.find(acc.id, req.path);
    if (file.isDir) throw new ApiError('validation', 'Folders have no file data.');
    // The mock carries metadata only; the viewer falls back to generated
    // artwork for binary types (real bytes exist only in the desktop app).
    return { data: '', mimeType: file.mimeType || 'application/octet-stream', size: file.size };
  }

  async openFile(req: FileRef & { mode: 'open' | 'edit'; app?: string }): Promise<OpenResult> {
    await latency(100, 180);
    const acc = this.account(req.accountId);
    const file = this.find(acc.id, req.path);
    if (file.isDir) throw new ApiError('validation', 'Folders open in the file browser.');
    if (req.mode === 'edit' && file.lock?.mode === 'read') {
      throw new ApiError(
        'locked',
        `“${file.name}” is opened in a mounted drive — read only. Editing is unavailable until it closes.`,
      );
    }
    this.recentFor(file, req.mode === 'edit' ? 'edited' : 'opened');
    let message = req.app
      ? `Opening “${file.name}” in ${req.app} (demo).`
      : `Opening “${file.name}” in its default app (demo).`;
    if (req.mode === 'edit') {
      message = file.lock?.mode === 'write'
        ? `“${file.name}” is already open for editing in SkyFiles (demo).`
        : `Editing “${file.name}” in SkyFiles (demo).`;
    } else if (file.lock?.mode === 'write') {
      message = `Opened a read-only copy — “${file.name}” is being edited in SkyFiles.`;
    }
    return { ok: true, message };
  }

  async listOpenWithApps(_req: FileRef): Promise<OpenWithApp[]> {
    await latency(60, 120);
    return [
      { id: 'text-editor', label: 'Text Editor' },
      { id: 'image-viewer', label: 'Image Viewer' },
      { id: 'media-player', label: 'Media Player' },
      { id: 'web-browser', label: 'Web Browser' },
    ];
  }

  async recordRecent(req: FileRef & { action: string }): Promise<void> {
    const acc = this.account(req.accountId);
    const file = this.find(acc.id, req.path);
    this.recentFor(file, req.action);
  }

  /* -------------------------------- cache -------------------------- */

  async getCacheStats(): Promise<CacheStats> {
    this.recalcStats();
    return clone(this.state.stats);
  }

  async clearCache(req: ClearCacheRequest): Promise<CacheStats> {
    await sleep(620);
    const s = this.state.stats;
    if (req.kind === 'thumbnails' || req.kind === 'all') {
      s.thumbnailBytes = 0;
      s.thumbnailCount = 0;
    }
    if (req.kind === 'content' || req.kind === 'all') {
      s.hotBytes = 0;
      s.streamBytes = 0;
      s.stagingBytes = 0;
      s.contentEntryCount = s.pinnedCount;
      if (req.kind === 'all') {
        s.pinnedBytes = 0;
        s.contentEntryCount = 0;
        s.pinnedCount = 0;
      }
    }
    this.recalcStats();
    return clone(s);
  }

  /* -------------------------------- mounts ------------------------- */

  async listMounts(): Promise<MountRecord[]> {
    return clone(this.state.mounts);
  }

  async suggestMountLocation(req: CreateMountRequest): Promise<MountSuggestion> {
    return clone(this.mountSuggestionInternal(req));
  }

  async createMount(req: CreateMountRequest): Promise<MountRecord> {
    await sleep(680);
    if (req.scope !== 'all') this.account(req.scope);
    const scopeName = req.scope === 'all' ? 'All clouds' : this.account(req.scope).name;
    if (this.state.mounts.some((m) => m.scope === req.scope)) {
      throw new ApiError('exists', `“${scopeName}” is already mounted. Unmount it first to change its mode or location.`);
    }
    if (req.mode !== 'auto' && req.mode !== 'fuse' && req.mode !== 'webdav') {
      throw new ApiError('validation', 'Unknown mount mode.');
    }
    const suggestion = this.mountSuggestionInternal(req);
    const location = (req.location || suggestion.location).trim();
    if (!location) throw new ApiError('validation', 'Mount target can’t be empty.');
    this.state.seq += 1;
    const record: MountRecord = {
      id: `mnt-${this.state.seq}`,
      scope: req.scope,
      scopeName,
      mode: suggestion.resolvedMode,
      location,
      pid: 4800 + (this.state.seq % 600),
      startedAt: new Date().toISOString(),
      status: 'live',
    };
    if (suggestion.resolvedMode === 'webdav') {
      record.username = 'skyfiles';
      record.token = `sf_dav_${Math.random().toString(36).slice(2, 10)}${Math.random().toString(36).slice(2, 6)}`;
    }
    this.state.mounts.push(record);
    record.configId = this.upsertMountConfig(scopeName, req.scope, suggestion.resolvedMode, suggestion.resolvedMode === 'fuse' ? location : '');
    return clone(record);
  }

  /** Saves (or updates, one per scope) the mount configuration. Returns its id. */
  private upsertMountConfig(scopeName: string, scope: string, mode: MountRecord['mode'], target: string): string {
    const now = new Date().toISOString();
    const existing = this.state.mountConfigs.find((c) => c.scope === scope);
    if (existing) {
      existing.scopeName = scopeName;
      existing.mode = mode;
      existing.target = target || undefined;
      existing.updatedAt = now;
      return existing.id;
    }
    this.state.seq += 1;
    const cfg: MountConfig = {
      id: `mntcfg-${this.state.seq}`,
      scope,
      scopeName,
      mode,
      target: target || undefined,
      createdAt: now,
      updatedAt: now,
    };
    this.state.mountConfigs.push(cfg);
    return cfg.id;
  }

  async unmountMount(req: { id: string }): Promise<void> {
    await sleep(420);
    const mount = this.state.mounts.find((m) => m.id === req.id);
    if (!mount) throw new ApiError('not-found', 'That mount is no longer active.');
    // Unmount stops the live mount only; its saved configuration stays.
    this.state.mounts = this.state.mounts.filter((m) => m.id !== req.id);
  }

  async listMountConfigs(): Promise<MountConfig[]> {
    return clone(this.state.mountConfigs);
  }

  async startMountConfig(req: { id: string }): Promise<MountRecord> {
    await sleep(480);
    const cfg = this.state.mountConfigs.find((c) => c.id === req.id);
    if (!cfg) throw new ApiError('not-found', 'That mount configuration no longer exists.');
    const live = this.state.mounts.find((m) => m.configId === cfg.id || m.scope === cfg.scope);
    if (live) return clone(live);
    const suggestion = this.mountSuggestionInternal({ scope: cfg.scope, mode: cfg.mode });
    this.state.seq += 1;
    const record: MountRecord = {
      id: `mnt-${this.state.seq}`,
      scope: cfg.scope,
      scopeName: cfg.scopeName,
      mode: cfg.mode,
      location: cfg.target || suggestion.location,
      pid: 4800 + (this.state.seq % 600),
      startedAt: new Date().toISOString(),
      status: 'live',
      configId: cfg.id,
    };
    if (cfg.mode === 'webdav') {
      record.username = 'skyfiles';
      record.token = `sf_dav_${Math.random().toString(36).slice(2, 10)}${Math.random().toString(36).slice(2, 6)}`;
    }
    this.state.mounts.push(record);
    return clone(record);
  }

  async updateMountConfig(req: { id: string; mode: MountMode; location?: string }): Promise<MountConfig> {
    await sleep(320);
    const cfg = this.state.mountConfigs.find((c) => c.id === req.id);
    if (!cfg) throw new ApiError('not-found', 'That mount configuration no longer exists.');
    if (this.state.mounts.some((m) => m.configId === cfg.id)) {
      throw new ApiError('conflict', 'Unmount this mount before editing its configuration.');
    }
    const suggestion = this.mountSuggestionInternal({ scope: cfg.scope, mode: req.mode, location: req.location });
    cfg.mode = suggestion.resolvedMode;
    if (suggestion.resolvedMode === 'fuse') cfg.target = (req.location || suggestion.location).trim();
    else cfg.target = undefined;
    cfg.updatedAt = new Date().toISOString();
    return clone(cfg);
  }

  async deleteMountConfig(req: { id: string }): Promise<void> {
    await sleep(320);
    const cfg = this.state.mountConfigs.find((c) => c.id === req.id);
    if (!cfg) throw new ApiError('not-found', 'That mount configuration no longer exists.');
    if (this.state.mounts.some((m) => m.configId === cfg.id)) {
      throw new ApiError('conflict', 'Unmount this mount before deleting its configuration.');
    }
    this.state.mountConfigs = this.state.mountConfigs.filter((c) => c.id !== cfg.id);
  }

  /* ------------------------------ transfers ------------------------ */

  async listTransfers(limit?: number): Promise<TransferRecord[]> {
    await sleep(18);
    this.tickTransfers();
    const sorted = [...this.state.transfers].sort((a, b) => {
      const ra = ACTIVE_TRANSFER_RANK[a.status];
      const rb = ACTIVE_TRANSFER_RANK[b.status];
      if (ra !== rb) return ra - rb;
      if (ra < 99) return (b.updatedAt || '').localeCompare(a.updatedAt || '');
      return (b.finishedAt || b.updatedAt || '').localeCompare(a.finishedAt || a.updatedAt || '');
    });
    const rows = (limit && limit > 0 ? sorted.slice(0, limit) : sorted).map((t) => ({
      ...t,
      resumable:
        (t.status === 'failed' || t.status === 'canceled') &&
        t.transferredBytes > 0 &&
        t.transferredBytes < t.totalBytes,
    }));
    return clone(rows);
  }

  async getTransferSummary(): Promise<TransferSummary> {
    await sleep(12);
    this.tickTransfers();
    const active = this.state.transfers.filter(isActiveTransfer);
    const history = this.state.transfers.filter((t) => !isActiveTransfer(t));
    let uploadBytesPerSecond = 0;
    let downloadBytesPerSecond = 0;
    let pendingBytes = 0;
    for (const t of active) {
      if (t.status === 'running') {
        if (t.kind === 'upload') uploadBytesPerSecond += t.bytesPerSecond;
        else downloadBytesPerSecond += t.bytesPerSecond;
      }
      pendingBytes += Math.max(0, t.totalBytes - t.transferredBytes);
    }
    return {
      activeCount: active.length,
      activeUploads: active.filter((t) => t.kind === 'upload').length,
      activeDownloads: active.filter((t) => t.kind === 'download').length,
      uploadBytesPerSecond: Math.round(uploadBytesPerSecond),
      downloadBytesPerSecond: Math.round(downloadBytesPerSecond),
      totalBytesPerSecond: Math.round(uploadBytesPerSecond + downloadBytesPerSecond),
      pendingBytes: Math.round(pendingBytes),
      historyCount: history.length,
      completedCount: history.filter((t) => t.status === 'completed').length,
      failedCount: history.filter((t) => t.status === 'failed').length,
    };
  }

  async clearTransferHistory(): Promise<void> {
    await sleep(140);
    this.tickTransfers();
    this.state.transfers = this.state.transfers.filter(isActiveTransfer);
  }

  private transferById(id: string): TransferRecord {
    const t = this.state.transfers.find((x) => x.id === id);
    if (!t) throw new ApiError('not-found', 'That transfer no longer exists.');
    return t;
  }

  async pauseTransfer(req: { id: string }): Promise<void> {
    await sleep(160);
    const t = this.transferById(req.id);
    if (t.status !== 'running' && t.status !== 'verifying' && t.status !== 'queued') {
      throw new ApiError('conflict', `Can’t pause a ${t.status} transfer.`);
    }
    t.status = 'paused';
    t.bytesPerSecond = 0;
    t.updatedAt = new Date().toISOString();
    delete this.state.transferSpeeds[t.id];
  }

  async resumeTransfer(req: { id: string }): Promise<void> {
    await sleep(200);
    const t = this.transferById(req.id);
    if (t.status !== 'paused') {
      throw new ApiError('conflict', `Can’t resume a ${t.status} transfer.`);
    }
    t.status = 'running';
    t.updatedAt = new Date().toISOString();
    this.state.transferSpeeds[t.id] = MB(1.5);
  }

  async retryTransfer(req: { id: string; restart: boolean }): Promise<void> {
    await sleep(240);
    const t = this.transferById(req.id);
    if (t.status !== 'failed' && t.status !== 'canceled') {
      throw new ApiError('conflict', `Can’t retry a ${t.status} transfer.`);
    }
    if (req.restart) t.transferredBytes = 0;
    t.status = 'running';
    t.error = undefined;
    t.finishedAt = undefined;
    t.updatedAt = new Date().toISOString();
    this.state.transferSpeeds[t.id] = MB(1.5);
  }

  async cancelTransfer(req: { id: string }): Promise<void> {
    await sleep(220);
    const t = this.transferById(req.id);
    if (!isActiveTransfer(t)) {
      throw new ApiError('conflict', `Can’t stop a ${t.status} transfer.`);
    }
    t.status = 'canceled';
    t.bytesPerSecond = 0;
    t.finishedAt = new Date().toISOString();
    t.updatedAt = t.finishedAt;
    delete this.state.transferSpeeds[t.id];
  }

  /* ---------------------------- data lifecycle --------------------- */

  async removeLocalData(): Promise<void> {
    await sleep(900);
    const platform = this.state.platform;
    const settings: Settings = { ...DEFAULT_SETTINGS };
    const stats = createSeedCacheStats(dataRootFor(platform.os));
    stats.hotBytes = 0;
    stats.pinnedBytes = 0;
    stats.streamBytes = 0;
    stats.thumbnailBytes = 0;
    stats.stagingBytes = 92 * 1024; // keep a tiny empty database footprint
    stats.contentBytes = 0;
    stats.contentEntryCount = 0;
    stats.thumbnailCount = 0;
    stats.pinnedCount = 0;
    stats.totalBytes = stats.stagingBytes;
    this.state = {
      settings,
      accounts: [],
      files: [],
      recent: [],
      mounts: [],
      mountConfigs: [],
      transfers: [],
      transferSpeeds: {},
      transferLastTick: Date.now(),
      stats,
      platform,
      seq: 100,
    };
  }
}

function clampNumber(value: unknown, min: number, max: number, fallback: number): number {
  const n = typeof value === 'number' ? value : Number(value);
  if (!Number.isFinite(n)) return fallback;
  return Math.min(max, Math.max(min, n));
}

function formatBytesShort(bytes: number): string {
  if (bytes >= GB(1)) return `${(bytes / GB(1)).toFixed(1)} GB`;
  if (bytes >= MB(1)) return `${(bytes / MB(1)).toFixed(bytes >= MB(100) ? 0 : 1)} MB`;
  if (bytes >= KB(1)) return `${Math.round(bytes / KB(1))} KB`;
  return `${bytes} B`;
}

/** Resolve the current theme for a stored preference (used by the UI). */
export function resolveTheme(mode: ThemeMode, systemPrefersDark: boolean): ResolvedTheme {
  if (mode === 'system') return systemPrefersDark ? 'dark' : 'light';
  return mode;
}

const mockApi = new MockSkyApi();
export default mockApi;
