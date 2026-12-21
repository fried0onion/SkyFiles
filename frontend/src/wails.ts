/**
 * Real Wails v3 adapter for the SkyFiles daemon API.
 *
 * Every frontend operation is translated here into the JSON envelope calls
 * handled by `internal/appservice.Service.Call` → `skyfilesd`. The browser
 * mock remains untouched; `selectApi()` in `api.ts` chooses between them.
 */
import * as Bridge from '../bindings/github.com/fried0onion/SkyFiles/internal/appservice/service.js';
import { debugLog, isDebugEnabled, redactForDebug, summarizeArgs } from './lib/debug';
import {
  ApiError,
  baseName,
  joinPath,
  parentPath,
  type Account,
  type AddAccountRequest,
  type CacheStats,
  type ClearCacheRequest,
  type CreateFolderRequest,
  type CreateMountRequest,
  type DownloadResult,
  type FieldSpec,
  type FileFlagRequest,
  type FileRef,
  type ListDirRequest,
  type ListDirResult,
  type MountConfig,
  type MountMode,
  type MountRecord,
  type MountSuggestion,
  type OpenResult,
  type OpenWithApp,
  type PlatformInfo,
  type PlaybackInfo,
  type PreviewArt,
  type ProviderSpec,
  type RecentEntry,
  type RecentItem,
  type RemoteFile,
  type RenameFileRequest,
  type SearchRequest,
  type Settings,
  type SkyApi,
  type TransferRecord,
  type TransferSummary,
  type UploadFilesRequest,
} from './api';

/* ------------------------------------------------------------------ */
/* Go wire shapes                                                      */
/* ------------------------------------------------------------------ */

interface GoAccount {
  id: string;
  provider: string;
  name: string;
  alias: string;
  config: Record<string, string> | null;
  createdAt: string;
}

interface GoRemoteFile {
  name: string;
  path: string; // unified VFS path ("/Alias/…")
  isDir: boolean;
  size: number;
  modifiedAt?: string;
  createdAt?: string;
  mimeType?: string;
  etag?: string;
  kind?: string;
  accountId?: string;
  accountName?: string;
  provider?: string;
  extra?: Record<string, string>;
  mediaUrl?: string;
  transcodeUrl?: string;
  playback?: PlaybackInfo;
}

interface GoSettings {
  cacheLimitBytes: number;
  thumbnailLimitBytes: number;
  hotRetentionDays: number;
  minFreeBytes: number;
  mountBase: string;
  theme: 'system' | 'light' | 'dark' | string;
  autoStart: boolean;
  thumbnailsEnabled: boolean;
  reduceTransparency: boolean;
  mountOnlyTray: boolean;
  videoPlayerEngine?: string;
}

interface GoRecentEntry {
  path: string;
  accountId: string;
  name: string;
  action: string;
  at: string;
}

interface GoLease {
  id: string;
  accountId: string;
  path: string;
  mode: 'read' | 'write';
  surface: string;
  sessionId: string;
  owner?: string;
  acquiredAt: string;
  expiresAt: string;
}

interface GoMountRecord {
  id: string;
  scope: string;
  scopeName: string;
  mode: 'fuse' | 'webdav';
  location: string;
  pid?: number;
  username?: string;
  token?: string;
  startedAt: string;
  status?: string;
  configId?: string;
}

interface GoMountConfig {
  id: string;
  scope: string;
  scopeName: string;
  mode: 'fuse' | 'webdav';
  target?: string;
  createdAt: string;
  updatedAt: string;
}

interface GoProviderSpec {
  id: string;
  name: string;
  description: string;
  color: string;
  glyph: string;
  fields: FieldSpec[] | null;
  oauth?: boolean;
  docsUrl?: string;
}

interface GoBootstrap {
  version: string;
  dataRoot: string;
  accounts: GoAccount[] | null;
  providerSpecs: GoProviderSpec[] | null;
  settings: GoSettings;
  favorites: string[] | null;
  recent: GoRecentEntry[] | null;
  mounts: GoMountRecord[] | null;
  cache: CacheStats;
  pinned: string[] | null;
  sessionId?: string;
  platform?: PlatformInfo;
}

interface Envelope<T = unknown> {
  ok: boolean;
  result?: T;
  error?: { code?: string; message?: string };
}

const GB = 1024 ** 3;
const MB = 1024 ** 2;

/* ------------------------------------------------------------------ */
/* Snapshot shared by the adapter                                      */
/* ------------------------------------------------------------------ */

let sessionId = '';
let platform: PlatformInfo = { os: 'Linux', skin: 'linux', material: 'fluent' };
let goSettings: GoSettings | null = null;
let accounts: GoAccount[] = [];
let providerSpecs: ProviderSpec[] = [];
let favorites: string[] = [];
let pinned = new Set<string>();
let leases: GoLease[] = [];
let booted = false;

const CODE_MAP: Record<string, string> = {
  already_exists: 'exists',
  invalid_request: 'validation',
  invalid_path: 'validation',
  validation: 'validation',
  not_found: 'not-found',
  not_supported: 'unsupported',
  insufficient_storage: 'too-large',
  permission: 'permission',
  auth: 'permission',
  daemon_unavailable: 'offline',
  unavailable: 'offline',
  oauth_failed: 'oauth',
  dirty_staging: 'staging',
};

async function rpc<T>(method: string, args: unknown = {}): Promise<T> {
  // Debug logging (see lib/debug.ts): method names, argument summaries
  // (keys/sizes only), error codes, and durations — never argument values,
  // file contents, credentials, or tokens. Disabled by default.
  const debug = isDebugEnabled();
  const started = debug ? performance.now() : 0;
  const elapsedMs = (): number => Math.round(performance.now() - started);
  if (debug) debugLog('rpc', `request ${method}`, summarizeArgs(args));
  let raw: string;
  try {
    raw = await Bridge.Call(method, JSON.stringify(args ?? {}));
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err);
    if (debug) debugLog('rpc', `bridge error ${method} durationMs=${elapsedMs()}`, redactForDebug(message).slice(0, 200));
    throw new ApiError('internal', message);
  }
  let env: Envelope<T>;
  try {
    env = JSON.parse(raw) as Envelope<T>;
  } catch {
    if (debug) debugLog('rpc', `unreadable response ${method} durationMs=${elapsedMs()}`);
    throw new ApiError('internal', 'SkyFiles Engine returned an unreadable response.');
  }
  if (!env.ok) {
    const code = env.error?.code ?? 'internal';
    if (debug) {
      debugLog('rpc', `error ${method} code=${code} durationMs=${elapsedMs()}`, redactForDebug(env.error?.message ?? '').slice(0, 200));
    }
    throw new ApiError(CODE_MAP[code] ?? code, env.error?.message ?? 'SkyFiles Engine request failed.');
  }
  if (debug) debugLog('rpc', `ok ${method} durationMs=${elapsedMs()}`);
  return env.result as T;
}

function norm(p: string): string {
  let out = (p || '/').replace(/\\/g, '/').trim();
  if (!out.startsWith('/')) out = `/${out}`;
  out = out.replace(/\/{2,}/g, '/');
  if (out.length > 1) out = out.replace(/\/+$/, '');
  return out || '/';
}

function toAccount(g: GoAccount): Account {
  return { ...g, config: g.config ?? {} };
}

function toSpec(g: GoProviderSpec): ProviderSpec {
  return { ...g, fields: g.fields ?? [] };
}

function applySnapshot(boot: GoBootstrap): void {
  accounts = boot.accounts ?? [];
  providerSpecs = (boot.providerSpecs ?? []).map(toSpec);
  goSettings = boot.settings;
  favorites = boot.favorites ?? [];
  pinned = new Set(boot.pinned ?? []);
  if (boot.sessionId) sessionId = boot.sessionId;
  if (boot.platform) platform = boot.platform;
  booted = true;
  // Counts only — account records and mount records can carry tokens.
  debugLog(
    'bootstrap',
    `snapshot accounts=${accounts.length} specs=${providerSpecs.length} mounts=${boot.mounts?.length ?? 0} ` +
      `favorites=${favorites.length} pinned=${pinned.size} ` +
      `cacheEntries=${boot.cache.contentEntryCount} pinnedCount=${boot.cache.pinnedCount} ` +
      `thumbnails=${boot.cache.thumbnailCount} cacheBytes=${boot.cache.totalBytes}`,
  );
}

async function refreshSnapshot(): Promise<void> {
  const [boot, lockList] = await Promise.all([
    rpc<GoBootstrap>('bootstrap'),
    rpc<GoLease[] | null>('locks.list').catch(() => [] as GoLease[]),
  ]);
  applySnapshot(boot);
  leases = lockList ?? [];
}

async function ensureBooted(): Promise<void> {
  if (!booted) await refreshSnapshot();
}

function accountById(id: string): GoAccount {
  const acc = accounts.find((a) => a.id === id);
  if (!acc) throw new ApiError('not-found', 'That cloud account no longer exists.');
  return acc;
}

function stuck(account: Pick<GoAccount, 'alias'>, path: string): string {
  const p = norm(path);
  return p === '/' ? `/${account.alias}` : `/${account.alias}${p}`;
}

/* ------------------------------------------------------------------ */
/* Conversions                                                         */
/* ------------------------------------------------------------------ */

function artFor(kind: string | undefined, name: string): PreviewArt {
  const ext = name.includes('.') ? name.toLowerCase().split('.').pop() ?? '' : '';
  switch (kind) {
    case 'image':
      return 'image';
    case 'video':
      return 'video';
    case 'audio':
      return 'audio';
    case 'archive':
      return 'archive';
    case 'code':
      return 'code';
    case 'text':
      return 'text';
    case 'pdf':
      return 'document';
    case 'folder':
      return 'folder';
    default:
      if (['xlsx', 'xls', 'csv', 'numbers'].includes(ext)) return 'spreadsheet';
      if (['pptx', 'ppt', 'key'].includes(ext)) return 'slides';
      if (['doc', 'docx', 'pdf', 'txt', 'md', 'rtf'].includes(ext)) return 'document';
      return 'none';
  }
}

function lockFor(unified: string): RemoteFile['lock'] {
  const matches = leases.filter((l) => l.path === unified);
  if (!matches.length) return null;
  // Prefer an own write lease, then any foreign lease.
  const ownWrite = matches.find((l) => l.sessionId === sessionId && l.mode === 'write');
  if (ownWrite) {
    return {
      mode: 'write',
      surface: 'skyfiles',
      label: 'Editing in SkyFiles',
      owner: ownWrite.owner || 'SkyFiles UI',
      since: ownWrite.acquiredAt,
    };
  }
  const ownRead = matches.find((l) => l.sessionId === sessionId && l.mode === 'read');
  if (ownRead) {
    return {
      mode: 'read',
      surface: 'skyfiles',
      label: 'Open in SkyFiles — read only',
      owner: ownRead.owner || 'SkyFiles UI',
      since: ownRead.acquiredAt,
    };
  }
  const foreign = matches[0];
  const surfaceLabel =
    foreign.surface === 'fuse'
      ? 'Mounted drive'
      : foreign.surface === 'webdav'
        ? 'WebDAV client'
        : foreign.surface === 'media'
          ? 'Media preview'
          : 'another app';
  return {
    mode: 'read',
    surface: 'mounted-drive',
    label: 'Opened in mounted drive — read only',
    owner: foreign.owner || surfaceLabel,
    since: foreign.acquiredAt,
  };
}

function fromGo(g: GoRemoteFile, account: GoAccount): RemoteFile {
  const unified = norm(g.path);
  const base = `/${account.alias}`;
  let remote = '/';
  if (unified !== base) remote = unified.startsWith(`${base}/`) ? unified.slice(base.length) : unified;
  const kind = g.kind || (g.isDir ? 'folder' : 'file');
  return {
    name: g.name,
    path: remote,
    isDir: g.isDir,
    size: g.size ?? 0,
    modifiedAt: g.modifiedAt,
    createdAt: g.createdAt,
    mimeType: g.mimeType,
    etag: g.etag,
    kind,
    accountId: account.id,
    accountName: account.alias,
    provider: account.provider,
    extra: g.extra,
    favorite: favorites.includes(unified),
    pinned: pinned.has(unified),
    lock: lockFor(unified),
    preview: { art: artFor(kind, g.name) },
    mediaUrl: g.mediaUrl || undefined,
    transcodeUrl: g.transcodeUrl || undefined,
    playback: g.playback ?? undefined,
  };
}

function bytesToBase64(bytes: Uint8Array): string {
  let binary = '';
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

function base64ToBytes(b64: string): Uint8Array {
  const binary = atob(b64);
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) out[i] = binary.charCodeAt(i);
  return out;
}

/**
 * Computes a lowercase hex SHA-256 for a chunk when WebCrypto is available.
 * Returns an empty string when the host webview has no SubtleCrypto (some
 * custom-scheme origins); the daemon still computes and verifies the full
 * staged-file SHA-256 in UploadSessionFinish.
 */
async function sha256HexBytes(bytes: Uint8Array): Promise<string> {
  try {
    const subtle = globalThis.crypto?.subtle;
    if (!subtle) return '';
    const copy = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer;
    const digest = await subtle.digest('SHA-256', copy);
    return Array.from(new Uint8Array(digest))
      .map((b) => b.toString(16).padStart(2, '0'))
      .join('');
  } catch {
    return '';
  }
}

interface GoUploadSession {
  id: string;
  accountId: string;
  remotePath: string;
  localPath: string;
  size: number;
  received: number;
  overwrite: boolean;
  sha256?: string;
  state: string;
}

const UPLOAD_CHUNK_BYTES = 8 * 1024 * 1024;

const TEXT_PREVIEW_BYTES = 12 * 1024;
const THUMB_MEDIA_KINDS = new Set(['image', 'video']);

async function enrichOne(file: RemoteFile): Promise<RemoteFile> {
  if (file.isDir) return file;
  const unified = stuck(accountById(file.accountId), file.path);
  const ext = file.name.toLowerCase().split('.').pop() ?? '';
  const isText =
    file.kind === 'text' ||
    file.kind === 'code' ||
    ['txt', 'md', 'json', 'yaml', 'yml', 'toml', 'csv', 'log', 'ini', 'cfg', 'xml', 'html', 'css', 'js', 'ts', 'py', 'go', 'rs', 'sh', 'sql'].includes(ext);
  const out: RemoteFile = { ...file, preview: { ...(file.preview ?? { art: 'none' }) } };
  if (isText && file.size <= 2 * MB) {
    try {
      const res = await rpc<{ data: string; length: number }>('files.read', {
        path: unified,
        offset: 0,
        length: TEXT_PREVIEW_BYTES,
        sessionId,
      });
      const text = new TextDecoder('utf-8', { fatal: false }).decode(base64ToBytes(res.data));
      out.preview = { ...out.preview, art: file.kind === 'code' ? 'code' : 'text', text };
    } catch {
      /* text previews are best effort — the UI falls back to generated art */
    }
  }
  if (THUMB_MEDIA_KINDS.has(file.kind ?? '')) {
    try {
      const thumb = await rpc<{ data: string; mimeType: string }>('files.thumbnail', { path: unified });
      out.thumbnailUrl = `data:${thumb.mimeType || 'image/webp'};base64,${thumb.data}`;
    } catch {
      /* thumbnails are best effort — the UI falls back to generated art */
    }
  }
  if (file.kind === 'video') {
    // Obtain ephemeral, per-file in-app playback URLs and codec/container
    // compatibility metadata from the daemon (never external player URLs).
    try {
      const media = await rpc<{
        mediaUrl?: string;
        transcodeUrl?: string;
        playback?: PlaybackInfo;
        engine?: string;
      }>('media.info', { path: unified, sessionId, surface: 'ui' });
      if (media.mediaUrl) out.mediaUrl = media.mediaUrl;
      if (media.transcodeUrl) out.transcodeUrl = media.transcodeUrl;
      if (media.playback) out.playback = media.playback;
      // Probe summary only — playback URLs carry ephemeral tokens.
      debugLog(
        'media',
        `media.info path=${unified} hasMediaUrl=${Boolean(media.mediaUrl)} hasTranscodeUrl=${Boolean(media.transcodeUrl)} ` +
          `container=${media.playback?.container ?? ''} videoCodec=${media.playback?.videoCodec ?? ''} ` +
          `audioCodec=${media.playback?.audioCodec ?? ''} webViewCompatible=${media.playback?.webViewCompatible ?? ''} ` +
          `engine=${media.playback?.recommendedEngine ?? media.engine ?? ''} durationSec=${media.playback?.durationSec ?? ''} ` +
          `${media.playback?.width ?? ''}x${media.playback?.height ?? ''}`,
      );
    } catch {
      /* Player modal will offer its in-app error/retry state if no stream is available. */
    }
  }
  return out;
}

async function enrichAll(files: RemoteFile[]): Promise<RemoteFile[]> {
  const out = new Array<RemoteFile>(files.length);
  let cursor = 0;
  const workers = Array.from({ length: Math.min(4, files.length) }, async () => {
    while (cursor < files.length) {
      const idx = cursor;
      cursor += 1;
      out[idx] = await enrichOne(files[idx]);
    }
  });
  await Promise.all(workers);
  return out;
}

function toFrontendMount(g: GoMountRecord): MountRecord {
  return {
    id: g.id,
    scope: g.scope,
    scopeName: g.scopeName,
    mode: g.mode,
    location: g.location,
    pid: g.pid,
    username: g.username,
    token: g.token,
    startedAt: g.startedAt,
    status: g.status === 'mounted' ? 'live' : g.status || 'live',
    configId: g.configId || undefined,
  };
}

function toFrontendMountConfig(g: GoMountConfig): MountConfig {
  return {
    id: g.id,
    scope: g.scope,
    scopeName: g.scopeName,
    mode: g.mode,
    target: g.target || undefined,
    createdAt: g.createdAt,
    updatedAt: g.updatedAt,
  };
}

function toGoSettings(s: GoSettings): Settings {
  const engine =
    s.videoPlayerEngine === 'mpv' || s.videoPlayerEngine === 'transcode'
      ? s.videoPlayerEngine
      : 'auto';
  return {
    theme: (s.theme === 'light' || s.theme === 'dark' ? s.theme : 'system') as Settings['theme'],
    reduceTransparency: Boolean(s.reduceTransparency),
    thumbnailsEnabled: Boolean(s.thumbnailsEnabled),
    cacheLimitGB: Math.round((s.cacheLimitBytes / GB) * 10) / 10,
    thumbnailLimitMB: Math.round(s.thumbnailLimitBytes / MB),
    hotRetentionDays: s.hotRetentionDays,
    minFreeSpaceGB: Math.round((s.minFreeBytes / GB) * 10) / 10,
    mountBasePath: s.mountBase,
    startAtLogin: Boolean(s.autoStart),
    mountOnlyTray: Boolean(s.mountOnlyTray),
    videoPlayerEngine: engine,
  };
}

function fromFrontendSettings(s: Settings): GoSettings {
  return {
    cacheLimitBytes: Math.max(1, Math.round(s.cacheLimitGB * GB)),
    thumbnailLimitBytes: Math.max(0, Math.round(s.thumbnailLimitMB * MB)),
    hotRetentionDays: Math.max(0, Math.round(s.hotRetentionDays)),
    minFreeBytes: Math.max(0, Math.round(s.minFreeSpaceGB * GB)),
    mountBase: s.mountBasePath.trim(),
    theme: s.theme,
    autoStart: Boolean(s.startAtLogin),
    thumbnailsEnabled: Boolean(s.thumbnailsEnabled),
    reduceTransparency: Boolean(s.reduceTransparency),
    mountOnlyTray: Boolean(s.mountOnlyTray),
    videoPlayerEngine: s.videoPlayerEngine,
  };
}

async function statFrontend(accountId: string, path: string): Promise<RemoteFile> {
  await ensureBooted();
  const acc = accountById(accountId);
  const g = await rpc<GoRemoteFile>('files.stat', { path: stuck(acc, path) });
  return enrichOne(fromGo(g, acc));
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

/* ------------------------------------------------------------------ */
/* API implementation                                                  */
/* ------------------------------------------------------------------ */

export function createWailsApi(): SkyApi {
  const api: SkyApi = {
    kind: 'wails',

    async getPlatformInfo(): Promise<PlatformInfo> {
      await ensureBooted();
      return { ...platform, reduceTransparen: platform.reduceTransparen || Boolean(goSettings?.reduceTransparency) };
    },

    async getSettings(): Promise<Settings> {
      await refreshSnapshot();
      return toGoSettings(goSettings!);
    },

    async updateSettings(patch: Partial<Settings>): Promise<Settings> {
      await refreshSnapshot();
      const merged: Settings = { ...toGoSettings(goSettings!), ...patch };
      // Keep the thumbnail budget inside the total cache budget.
      if (merged.thumbnailLimitMB / 1024 > merged.cacheLimitGB) {
        merged.thumbnailLimitMB = Math.max(32, Math.floor(merged.cacheLimitGB * 1024));
      }
      const saved = await rpc<GoSettings>('settings.save', { settings: fromFrontendSettings(merged) });
      goSettings = saved;
      if (goSettings.reduceTransparency) platform = { ...platform, reduceTransparen: true };
      return toGoSettings(saved);
    },

    async listProviders(): Promise<ProviderSpec[]> {
      await ensureBooted();
      return providerSpecs.map((p) => ({ ...p, fields: p.fields.map((f) => ({ ...f })) }));
    },

    async listAccounts(): Promise<Account[]> {
      await ensureBooted();
      return accounts.map(toAccount);
    },

    async addAccount(req: AddAccountRequest): Promise<Account> {
      await ensureBooted();
      const spec = providerSpecs.find((p) => p.id === req.provider);
      if (!spec) throw new ApiError('not-found', 'Unknown cloud provider.');
      const fields = req.fields ?? {};
      if (spec.oauth) {
        const start = await rpc<{ flowId: string; url: string }>('oauth.start', {
          provider: spec.id,
          name: req.name,
          clientId: fields.client_id ?? fields.clientId ?? '',
          clientSecret: fields.client_secret ?? fields.clientSecret ?? '',
          accountType: fields.account_type ?? fields.accountType ?? 'common',
        });
        // The daemon opens the system browser. Poll until the callback completes.
        for (let i = 0; i < 260; i += 1) {
          await new Promise((resolve) => setTimeout(resolve, 1100));
          try {
            const poll = await rpc<{ status: string; account?: GoAccount }>('oauth.poll', { flowId: start.flowId });
            if (poll.status === 'complete' && poll.account) {
              await refreshSnapshot();
              return toAccount(poll.account);
            }
          } catch (err) {
            if (err instanceof ApiError && err.code === 'oauth') throw err;
            throw err;
          }
        }
        await rpc('oauth.cancel', { flowId: start.flowId }).catch(() => undefined);
        throw new ApiError('timeout', 'Sign-in timed out. Please try again.');
      }
      const config: Record<string, string> = {};
      const credentials: Record<string, string> = {};
      for (const f of spec.fields) {
        if (f.type === 'info') continue;
        const value = String(fields[f.key] ?? '').trim();
        if (!value) continue;
        if (f.secret || f.type === 'secret') credentials[f.key] = value;
        else config[f.key] = value;
      }
      const created = await rpc<GoAccount>('accounts.add', {
        provider: spec.id,
        name: req.name,
        config,
        credentials,
      });
      await refreshSnapshot();
      return toAccount(created);
    },

    async removeAccount(req: { accountId: string }): Promise<void> {
      await rpc('accounts.remove', { id: req.accountId });
      await refreshSnapshot();
    },

    async listDir(req: ListDirRequest): Promise<ListDirResult> {
      await refreshSnapshot();
      const acc = accountById(req.accountId);
      const path = norm(req.path);
      const prefix = stuck(acc, '/');
      const [listing, folder] = await Promise.all([
        rpc<GoRemoteFile[]>('files.list', { path: stuck(acc, path) }),
        path === '/' ? Promise.resolve(null) : rpc<GoRemoteFile>('files.stat', { path: prefix + path }).catch(() => null),
      ]);
      const entries = await enrichAll((listing ?? []).map((g) => fromGo(g, acc)));
      return {
        accountId: acc.id,
        path,
        entries,
        folder: folder ? fromGo(folder, acc) : null,
      };
    },

    async searchFiles(req: SearchRequest): Promise<RemoteFile[]> {
      await refreshSnapshot();
      if (!req.query.trim()) return [];
      if (req.accountId) accountById(req.accountId);
      const g = await rpc<GoRemoteFile[]>('files.search', {
        path: req.accountId ? stuck(accountById(req.accountId), '/') : '/',
        query: req.query,
        limit: req.limit && req.limit > 0 ? req.limit : 80,
      });
      const mapped: RemoteFile[] = [];
      for (const item of g ?? []) {
        const acc = accounts.find((a) => a.id === item.accountId);
        if (acc) mapped.push(fromGo(item, acc));
      }
      return enrichAll(mapped);
    },

    async listFavorites(): Promise<RemoteFile[]> {
      await refreshSnapshot();
      const out: RemoteFile[] = [];
      for (const unified of favorites) {
        try {
          const g = await rpc<GoRemoteFile>('files.stat', { path: unified });
          const acc = accounts.find((a) => a.id === g.accountId) ?? accounts.find((a) => unified.startsWith(`/${a.alias}`));
          if (acc) out.push(fromGo(g, acc));
        } catch {
          /* stale favorite — skip */
        }
      }
      out.sort((a, b) => (b.modifiedAt ?? '').localeCompare(a.modifiedAt ?? ''));
      return out;
    },

    async listRecent(): Promise<RecentItem[]> {
      await refreshSnapshot();
      const rows = await rpc<GoRecentEntry[] | null>('recent.list');
      const entries = (rows ?? []).slice(0, 40);
      const items: RecentItem[] = [];
      for (const row of entries) {
        const acc = accounts.find((a) => a.id === row.accountId);
        let file: RemoteFile | null = null;
        if (acc) {
          try {
            const g = await rpc<GoRemoteFile>('files.stat', { path: row.path });
            file = fromGo(g, acc);
          } catch {
            file = null;
          }
        }
        const entry: RecentEntry = {
          path: row.path,
          accountId: row.accountId,
          name: row.name,
          action: row.action,
          at: row.at,
        };
        items.push({ entry, file });
      }
      return items;
    },

    async clearRecent(): Promise<void> {
      await rpc('recent.clear');
    },

    async createFolder(req: CreateFolderRequest): Promise<RemoteFile> {
      await ensureBooted();
      const acc = accountById(req.accountId);
      const newPath = joinPath(norm(req.parentPath), req.name.trim());
      await rpc('files.mkdir', { path: stuck(acc, newPath), sessionId });
      return statFrontend(acc.id, newPath);
    },

    async renameFile(req: RenameFileRequest): Promise<RemoteFile> {
      await ensureBooted();
      const acc = accountById(req.accountId);
      const src = norm(req.path);
      const dst = joinPath(parentPath(src), req.newName.trim());
      await rpc('files.move', { src: stuck(acc, src), dst: stuck(acc, dst), sessionId });
      return statFrontend(acc.id, dst);
    },

    async deleteFile(req: FileRef): Promise<void> {
      await ensureBooted();
      const acc = accountById(req.accountId);
      await rpc('files.delete', { path: stuck(acc, req.path), sessionId });
    },

    async uploadFiles(req: UploadFilesRequest): Promise<RemoteFile[]> {
      await ensureBooted();
      const acc = accountById(req.accountId);
      const parent = norm(req.parentPath);
      const existing = new Set<string>();
      try {
        const listing = await rpc<GoRemoteFile[]>('files.list', { path: stuck(acc, parent) });
        for (const f of listing ?? []) existing.add(f.name.toLowerCase());
      } catch {
        /* listing is only used to avoid name collisions */
      }
      const taken = (name: string): string => {
        if (!existing.has(name.toLowerCase())) return name;
        const dot = name.lastIndexOf('.');
        const stem = dot > 0 ? name.slice(0, dot) : name;
        const ext = dot > 0 ? name.slice(dot) : '';
        for (let i = 2; i < 1000; i += 1) {
          const cand = `${stem} (${i})${ext}`;
          if (!existing.has(cand.toLowerCase())) return cand;
        }
        return `${stem}-${Date.now()}${ext}`;
      };
      const created: RemoteFile[] = [];
      // Match pending chunked upload sessions so an interrupted upload resumes
      // from the last daemon-verified byte offset instead of restarting.
      const pendingSessions =
        (await rpc<GoUploadSession[] | null>('uploads.list').catch(() => [] as GoUploadSession[])) ?? [];
      for (let i = 0; i < req.files.length; i += 1) {
        const meta = req.files[i];
        const fileObj = meta.rawFile;
        if (!fileObj) {
          throw new ApiError('validation', `The contents of “${meta.name}” were not provided by the browser.`);
        }
        const name = taken(meta.name);
        existing.add(name.toLowerCase());
        const remotePath = joinPath(parent, name);
        const target = stuck(acc, remotePath);
        let sess = pendingSessions.find(
          (p) =>
            p.accountId === acc.id &&
            p.remotePath === remotePath &&
            p.size === fileObj.size &&
            p.overwrite === false &&
            p.state === 'staging',
        );
        if (!sess) {
          sess = await rpc<GoUploadSession>('uploads.create', {
            path: target,
            size: fileObj.size,
            overwrite: false,
            sha256: '',
            surface: 'ui',
            sessionId,
            owner: 'SkyFiles UI',
          });
        }
        debugLog('upload', `session ready id=${sess.id} received=${sess.received ?? 0} size=${fileObj.size} name=${name}`);
        let offset = Math.max(0, Math.min(sess.received ?? 0, fileObj.size));
        let resyncs = 0;
        while (offset < fileObj.size) {
          const end = Math.min(offset + UPLOAD_CHUNK_BYTES, fileObj.size);
          const bytes = new Uint8Array(await fileObj.slice(offset, end).arrayBuffer());
          const data = bytesToBase64(bytes);
          const chunkSha = await sha256HexBytes(bytes);
          let acked = false;
          let lastErr: unknown = null;
          for (let attempt = 0; attempt < 4 && !acked; attempt += 1) {
            try {
              const next = await rpc<GoUploadSession>('uploads.append', {
                id: sess.id,
                offset,
                data,
                sha256: chunkSha,
              });
              offset = next.received ?? end;
              debugLog('upload', `chunk ack id=${sess.id} offset=${offset}/${fileObj.size}`);
              acked = true;
            } catch (err) {
              lastErr = err;
              if (err instanceof ApiError && (err.code === 'conflict' || err.code === 'validation') && resyncs < 3) {
                // Offset mismatch: re-read the session and continue from the
                // daemon's authoritative received offset.
                resyncs += 1;
                const list =
                  (await rpc<GoUploadSession[] | null>('uploads.list').catch(() => [] as GoUploadSession[])) ?? [];
                const current = list.find((s) => s.id === sess.id);
                if (current) {
                  offset = Math.max(0, Math.min(current.received, fileObj.size));
                  debugLog('upload', `offset resync id=${sess.id} offset=${offset}/${fileObj.size}`);
                  acked = true;
                  break;
                }
              }
              await new Promise((resolve) => setTimeout(resolve, 300 * 2 ** attempt));
            }
          }
          if (!acked) {
            throw lastErr instanceof Error
              ? lastErr
              : new ApiError('internal', `Upload of “${meta.name}” was interrupted; run it again to resume.`);
          }
        }
        const fin = await rpc<{
          file: GoRemoteFile;
          verified: boolean;
          sha256?: string;
          verification?: string;
          resumed?: boolean;
        }>('uploads.finish', { id: sess.id, surface: 'ui', sessionId, owner: 'SkyFiles UI' });
        debugLog('upload', `session finished id=${sess.id} verified=${fin.verified} resumed=${fin.resumed ?? false} verification=${fin.verification ?? ''}`);
        created.push(fromGo(fin.file, acc));
      }
      return enrichAll(created);
    },

    async setPinned(req: FileFlagRequest): Promise<RemoteFile> {
      await ensureBooted();
      const acc = accountById(req.accountId);
      const unified = stuck(acc, req.path);
      const next = req.pinned ?? !pinned.has(unified);
      await rpc(next ? 'files.pin' : 'files.unpin', { path: unified, sessionId });
      await refreshSnapshot();
      return statFrontend(acc.id, req.path);
    },

    async setFavorite(req: FileFlagRequest): Promise<RemoteFile> {
      await ensureBooted();
      const acc = accountById(req.accountId);
      const unified = stuck(acc, req.path);
      const next = req.favorite ?? !favorites.includes(unified);
      const res = await rpc<{ favorites: string[] }>(next ? 'favorites.add' : 'favorites.remove', { path: unified });
      favorites = res.favorites ?? favorites;
      return statFrontend(acc.id, req.path);
    },

    async downloadFile(req: FileRef): Promise<DownloadResult> {
      await ensureBooted();
      const acc = accountById(req.accountId);
      const res = await rpc<{ data: string; name: string; size: number; mimeType: string }>('files.download', {
        path: stuck(acc, req.path),
        sessionId,
      });
      const bytes = base64ToBytes(res.data);
      const buffer = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength) as ArrayBuffer;
      const blob = new Blob([buffer], { type: res.mimeType || 'application/octet-stream' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = res.name || baseName(req.path);
      a.style.display = 'none';
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(url), 15_000);
      return { fileName: res.name || baseName(req.path), size: res.size ?? bytes.length, simulated: false };
    },

    async readFileData(req: FileRef): Promise<{ data: string; mimeType: string; size: number }> {
      await ensureBooted();
      const acc = accountById(req.accountId);
      const unified = stuck(acc, req.path);
      const st = await statFrontend(acc.id, req.path).catch(() => null);
      const size = st?.size ?? 0;
      const length = size > 0 ? Math.min(size, 4 * MB) : 4 * MB;
      const res = await rpc<{ data: string; length: number }>('files.read', {
        path: unified,
        offset: 0,
        length,
        sessionId,
      });
      return {
        data: res.data,
        mimeType: st?.mimeType || 'application/octet-stream',
        size: size || res.length,
      };
    },

    async openFile(req: FileRef & { mode: 'open' | 'edit'; app?: string }): Promise<OpenResult> {
      await ensureBooted();
      const res = await rpc<{ message?: string; localPath?: string }>('files.open', {
        accountId: req.accountId,
        path: req.path,
        mode: req.mode,
        app: req.app ?? '',
      });
      return { ok: true, message: res?.message, localPath: res?.localPath };
    },

    async listOpenWithApps(req: FileRef): Promise<OpenWithApp[]> {
      await ensureBooted();
      const list = await rpc<OpenWithApp[] | null>('files.openWithApps', { path: req.path });
      return list ?? [];
    },

    async recordRecent(req: FileRef & { action: string }): Promise<void> {
      await ensureBooted();
      const acc = accounts.find((a) => a.id === req.accountId);
      if (!acc) return;
      await rpc('recent.add', {
        path: stuck(acc, req.path),
        accountId: acc.id,
        name: baseName(req.path),
        action: req.action,
      });
    },

    async getCacheStats(): Promise<CacheStats> {
      const stats = await rpc<CacheStats>('cache.stats');
      return stats;
    },

    async clearCache(req: ClearCacheRequest): Promise<CacheStats> {
      const kind = req.kind === 'thumbnails' ? 'thumbs' : req.kind;
      await rpc('cache.clear', { kind });
      return rpc<CacheStats>('cache.stats');
    },

    async listMounts(): Promise<MountRecord[]> {
      const list = await rpc<GoMountRecord[] | null>('mounts.list');
      return (list ?? []).map(toFrontendMount);
    },

    async suggestMountLocation(req: CreateMountRequest): Promise<MountSuggestion> {
      await ensureBooted();
      const scopeName = req.scope === 'all' ? 'All Clouds' : accountById(req.scope).name;
      if (req.mode === 'webdav') {
        return {
          location: `http://127.0.0.1:<auto>/dav/${slugify(scopeName)}/`,
          resolvedMode: 'webdav',
          kind: 'url',
          hint: 'No kernel driver needed. Sign in as “skyfiles” with the access token generated by SkyFiles Engine.',
        };
      }
      const base = (goSettings?.mountBase || '~/SkyFiles').replace(/[\\/]+$/, '');
      return {
        location: `${base}/${scopeName}`,
        resolvedMode: 'fuse',
        kind: 'path',
        hint: 'Requires WinFsp on Windows or macFUSE on macOS. Linux uses the kernel FUSE driver; auto mode falls back to WebDAV if needed.',
      };
    },

    async createMount(req: CreateMountRequest): Promise<MountRecord> {
      const args: Record<string, unknown> = { scope: req.scope, mode: req.mode };
      if (req.mode !== 'webdav' && req.location && req.location.trim()) args.target = req.location.trim();
      const rec = await rpc<GoMountRecord>('mounts.mount', args);
      return toFrontendMount(rec);
    },

    async unmountMount(req: { id: string }): Promise<void> {
      await rpc('mounts.unmount', { id: req.id });
    },

    async listMountConfigs(): Promise<MountConfig[]> {
      const list = await rpc<GoMountConfig[] | null>('mounts.configs');
      return (list ?? []).map(toFrontendMountConfig);
    },

    async startMountConfig(req: { id: string }): Promise<MountRecord> {
      const rec = await rpc<GoMountRecord>('mounts.startConfig', { id: req.id });
      return toFrontendMount(rec);
    },

    async updateMountConfig(req: { id: string; mode: MountMode; location?: string }): Promise<MountConfig> {
      const args: Record<string, unknown> = { id: req.id, mode: req.mode };
      if (req.location) args.target = req.location;
      const cfg = await rpc<GoMountConfig>('mounts.updateConfig', args);
      return toFrontendMountConfig(cfg);
    },

    async deleteMountConfig(req: { id: string }): Promise<void> {
      await rpc('mounts.deleteConfig', { id: req.id });
    },

    async listTransfers(limit?: number): Promise<TransferRecord[]> {
      const rows = await rpc<TransferRecord[] | null>('transfers.list', { limit: limit ?? 0 });
      return rows ?? [];
    },

    async getTransferSummary(): Promise<TransferSummary> {
      const summary = await rpc<TransferSummary | null>('transfers.summary', {});
      return (
        summary ?? {
          activeCount: 0,
          activeUploads: 0,
          activeDownloads: 0,
          uploadBytesPerSecond: 0,
          downloadBytesPerSecond: 0,
          totalBytesPerSecond: 0,
          pendingBytes: 0,
          historyCount: 0,
          completedCount: 0,
          failedCount: 0,
        }
      );
    },

    async pauseTransfer(req: { id: string }): Promise<void> {
      await rpc('transfers.pause', { id: req.id });
    },

    async resumeTransfer(req: { id: string }): Promise<void> {
      await rpc('transfers.resume', { id: req.id });
    },

    async cancelTransfer(req: { id: string }): Promise<void> {
      await rpc('transfers.cancel', { id: req.id });
    },

    async retryTransfer(req: { id: string; restart: boolean }): Promise<void> {
      await rpc('transfers.retry', { id: req.id, restart: req.restart });
    },

    async clearTransferHistory(): Promise<void> {
      await rpc('transfers.clearHistory', {});
    },

    async removeLocalData(): Promise<void> {
      await rpc('uninstall.execute', { mode: 'everything', force: false });
      // The daemon stopped and the data root is gone; next call starts fresh.
      booted = false;
      accounts = [];
      favorites = [];
      pinned = new Set();
      leases = [];
      await refreshSnapshot();
    },
  };
  return api;
}
