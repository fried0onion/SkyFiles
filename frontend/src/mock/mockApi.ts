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
  type MountMode,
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
  SEED_RECENT,
  SECRET_FIELD_KEYS,
  createSeedCacheStats,
  createSeedFiles,
  dataRootFor,
  inferFileMeta,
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
  stats: CacheStats;
  platform: PlatformInfo;
  seq: number;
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
  return {
    settings,
    accounts: SEED_ACCOUNTS.map((a) => ({ ...a, config: { ...a.config } })),
    files: createSeedFiles(),
    recent: SEED_RECENT.map((r) => ({ ...r })),
    mounts: SEED_MOUNTS.map((m) => ({ ...m })),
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
      const file: RemoteFile = {
        name,
        path: joinPath(parent, name),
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
      };
      this.state.files.push(file);
      created.push(file);
    }
    for (const file of created.slice(0, 8)) this.recentFor(file, 'uploaded');
    return created.map((f) => this.decorate(f));
  }

  async setPinned(req: FileFlagRequest): Promise<RemoteFile> {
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
    file.pinned = next;
    const s = this.state.stats;
    if (next) {
      s.pinnedBytes += file.size;
      s.pinnedCount += 1;
    } else {
      s.pinnedBytes = Math.max(0, s.pinnedBytes - file.size);
      s.pinnedCount = Math.max(0, s.pinnedCount - 1);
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
    await sleep(520);
    const acc = this.account(req.accountId);
    const file = this.find(acc.id, req.path);
    if (file.isDir) throw new ApiError('validation', 'Folders can’t be downloaded as a single file yet.');
    this.recentFor(file, 'downloaded');
    return { fileName: file.name, size: file.size, simulated: true };
  }

  async openFile(req: FileRef & { mode: 'open' | 'edit' }): Promise<OpenResult> {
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
    let message = `Opening “${file.name}” in its default app (demo).`;
    if (req.mode === 'edit') {
      message = file.lock?.mode === 'write'
        ? `“${file.name}” is already open for editing in SkyFiles (demo).`
        : `Editing “${file.name}” in SkyFiles (demo).`;
    } else if (file.lock?.mode === 'write') {
      message = `Opened a read-only copy — “${file.name}” is being edited in SkyFiles.`;
    }
    return { ok: true, message };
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
    return clone(record);
  }

  async removeMount(req: { id: string }): Promise<void> {
    await sleep(420);
    const mount = this.state.mounts.find((m) => m.id === req.id);
    if (!mount) throw new ApiError('not-found', 'That mount is no longer active.');
    this.state.mounts = this.state.mounts.filter((m) => m.id !== req.id);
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
