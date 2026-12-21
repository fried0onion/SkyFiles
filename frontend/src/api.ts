/**
 * SkyFiles frontend API surface.
 *
 * Everything the UI knows about the backend is declared in this file. The
 * types mirror the JSON shapes of `internal/model` (Go) so the same payloads
 * cross the Wails bridge unchanged. `SkyApi` is deliberately shaped like a
 * request/response RPC facade: every method takes at most one plain object and
 * returns plain JSON, which maps 1:1 onto
 *
 *     window.go.main.AppService.Call(method, JSON.stringify(payload))
 *
 * (see `src/wails.ts` for the placeholder adapter).
 *
 * The browser demo uses `mockApi` from `src/mock/mockApi.ts`.
 */
import mockApi from './mock/mockApi';
import { createWailsApi } from './wails';

/* ------------------------------------------------------------------ */
/* Shared unions                                                       */
/* ------------------------------------------------------------------ */

export type Skin = 'macos' | 'windows' | 'linux';
export type ThemeMode = 'system' | 'light' | 'dark';
export type ResolvedTheme = 'light' | 'dark';
export type ViewName = 'files' | 'favorites' | 'recent' | 'mounts' | 'transfers' | 'settings';
export type ViewMode = 'grid' | 'list';
export type SortKey = 'name' | 'size' | 'modified' | 'kind';
export type MountMode = 'auto' | 'fuse' | 'webdav';
export type MountRecordMode = 'fuse' | 'webdav';
export type ToastTone = 'success' | 'info' | 'error' | 'lock';

/* ------------------------------------------------------------------ */
/* Model types (mirroring internal/model/*.go)                         */
/* ------------------------------------------------------------------ */

/** One configured cloud connection. `alias` is the unified VFS root folder. */
export interface Account {
  id: string;
  provider: string;
  name: string;
  alias: string;
  /** Non-secret configuration only. Secrets are never returned to the UI. */
  config: Record<string, string>;
  createdAt: string;
}

export interface Choice {
  value: string;
  label: string;
}

export interface FieldSpec {
  key: string;
  label: string;
  /** text | secret | path | url | choice | info */
  type: string;
  required: boolean;
  placeholder?: string;
  help?: string;
  default?: string;
  choices?: Choice[];
  secret?: boolean;
}

/** Onboarding descriptor for a provider implementation. */
export interface ProviderSpec {
  id: string;
  name: string;
  description: string;
  color: string;
  glyph: string;
  fields: FieldSpec[];
  oauth?: boolean;
  docsUrl?: string;
}

/**
 * Fine-grained preview hints. In the browser demo these drive the procedural
 * SVG thumbnails; the real adapter renders `RemoteFile.thumbnailUrl` (a local
 * 720p thumbnail served by the daemon) instead.
 */
export type PreviewArt =
  | 'image'
  | 'video'
  | 'document'
  | 'spreadsheet'
  | 'slides'
  | 'text'
  | 'code'
  | 'design'
  | 'archive'
  | 'audio'
  | 'folder'
  | 'none';

export interface PreviewSpec {
  art: PreviewArt;
  /** Artwork preset for the procedural mock thumbnails. */
  preset?: string;
  /** Short text preview (mock text/markdown files). */
  text?: string;
  /** Folder summary computed by the backend listing, e.g. "6 items · 12 MB". */
  summary?: string;
  /** Media duration, e.g. "2:14". */
  duration?: string;
  /** Page count for documents. */
  pages?: number;
}

/** An open lease that restricts what other surfaces may do with a file. */
export interface FileLock {
  /** read = another surface holds a read lease; write = SkyFiles is editing. */
  mode: 'read' | 'write';
  surface: 'mounted-drive' | 'skyfiles';
  label: string;
  owner?: string;
  since?: string;
}

/**
 * Normalized file/folder entry. Core fields match `model.RemoteFile`; paths are
 * provider-relative and always start with "/". The optional UI fields are
 * enriched by SkyFiles from leases, the offline pin index and favorites
 * (the mock backend does this inline).
 */
export interface RemoteFile {
  name: string;
  path: string;
  isDir: boolean;
  size: number;
  modifiedAt?: string;
  createdAt?: string;
  mimeType?: string;
  etag?: string;
  kind?: string;
  accountId: string;
  accountName: string;
  provider: string;
  extra?: Record<string, string>;

  /* UI enrichment */
  pinned?: boolean;
  favorite?: boolean;
  lock?: FileLock | null;
  preview?: PreviewSpec;
  /** Local 720p thumbnail URL (data: or daemon URL). Undefined while pending. */
  thumbnailUrl?: string;
  /** Media analysis hints for in-app playback (populated by the backend). */
  playback?: PlaybackInfo;
  /** Direct in-app HTTP stream URL for compatible media. */
  mediaUrl?: string;
  /** In-app ffmpeg transcode stream URL; append ?start=<sec> (or &start=) to seek. */
  transcodeUrl?: string;
}

/** Media inspection result used to choose an in-app playback engine. */
export interface PlaybackInfo {
  path: string;
  container?: string;
  videoCodec?: string;
  audioCodec?: string;
  width?: number;
  height?: number;
  durationSec?: number;
  bitrate?: number;
  subtitleStreams?: number;
  audioStreams?: number;
  webViewCompatible: boolean;
  recommendedEngine: 'webview' | 'transcode' | 'mpv' | string;
  reason?: string;
}

/** One active or historical upload/download transfer. */
export interface TransferRecord {
  id: string;
  kind: 'upload' | 'download';
  accountId?: string;
  accountName?: string;
  remotePath?: string;
  name: string;
  localPath?: string;
  totalBytes: number;
  transferredBytes: number;
  bytesPerSecond: number;
  protocol?: string;
  status: 'queued' | 'running' | 'verifying' | 'paused' | 'completed' | 'failed' | 'canceled';
  error?: string;
  resumed?: boolean;
  verified?: boolean;
  /** Failed/canceled only: partial data exists, so retry resumes instead of restarting. */
  resumable?: boolean;
  sha256?: string;
  verification?: string;
  startedAt: string;
  updatedAt: string;
  finishedAt?: string;
}

/** Aggregate snapshot of active transfer activity and history counts. */
export interface TransferSummary {
  activeCount: number;
  activeUploads: number;
  activeDownloads: number;
  uploadBytesPerSecond: number;
  downloadBytesPerSecond: number;
  totalBytesPerSecond: number;
  pendingBytes: number;
  historyCount: number;
  completedCount: number;
  failedCount: number;
}

export interface Quota {
  used: number;
  total: number;
}

export interface MountRecord {
  id: string;
  /** "all" or an account id. */
  scope: string;
  scopeName: string;
  mode: MountRecordMode;
  location: string;
  pid?: number;
  username?: string;
  token?: string;
  startedAt: string;
  /** "live" | "starting" | "error" */
  status?: string;
  /** Saved MountConfig this live mount was started from, if any. */
  configId?: string;
}

/** A saved mount setup ("all" or an account id), kept across unmounts. */
export interface MountConfig {
  id: string;
  scope: string;
  scopeName: string;
  mode: MountRecordMode;
  /** FUSE mountpoint; empty for WebDAV (fresh loopback port each start). */
  target?: string;
  createdAt: string;
  updatedAt: string;
}

export interface CacheStats {
  root: string;
  cacheLimitBytes: number;
  thumbnailLimitBytes: number;
  contentBytes: number;
  hotBytes: number;
  pinnedBytes: number;
  streamBytes: number;
  thumbnailBytes: number;
  stagingBytes: number;
  totalBytes: number;
  freeBytes: number;
  thumbnailCount: number;
  contentEntryCount: number;
  pinnedCount: number;
}

export interface RecentEntry {
  /** Unified VFS path, e.g. "/Google Drive/Documents/notes.md". */
  path: string;
  accountId: string;
  name: string;
  /** opened | edited | previewed | downloaded | uploaded | created */
  action: string;
  at: string;
}

export interface PlatformInfo {
  /** macOS | windows | linux */
  os: string;
  /** macos | windows | linux */
  skin: Skin;
  /** liquid-glass | translucent | mica | fluent | solid */
  material: string;
  osVersion?: string;
  reducedMotion?: boolean;
  reduceTransparen?: boolean;
  accentColor?: string;
}

/** Application settings exposed by the settings service. */
export interface Settings {
  theme: ThemeMode;
  reduceTransparency: boolean;
  thumbnailsEnabled: boolean;
  /** Total cache budget in GB. */
  cacheLimitGB: number;
  /** Thumbnail cache budget in MB. */
  thumbnailLimitMB: number;
  /** Days a downloaded file stays in the hot cache. */
  hotRetentionDays: number;
  /** Minimum free disk space to keep, in GB. */
  minFreeSpaceGB: number;
  /** Local folder under which FUSE mounts are created. */
  mountBasePath: string;
  startAtLogin: boolean;
  /** Keep SkyFiles Engine and mounts running in the tray when the window closes. */
  mountOnlyTray: boolean;
  /** In-app video player engine: auto = OS/WebView + in-app fallback. */
  videoPlayerEngine: 'auto' | 'mpv' | 'transcode';
}

/* ------------------------------------------------------------------ */
/* RPC request / response payloads                                     */
/* ------------------------------------------------------------------ */

export interface FileRef {
  accountId: string;
  /** Provider-relative path, e.g. "/Documents/notes.md". */
  path: string;
}

export interface ListDirRequest {
  accountId: string;
  path: string;
}

export interface ListDirResult {
  accountId: string;
  path: string;
  entries: RemoteFile[];
  /** Enriched record of the folder being listed (null for an account root). */
  folder: RemoteFile | null;
}

export interface SearchRequest {
  query: string;
  accountId?: string;
  limit?: number;
}

/** Recent entry joined with the current file record (null if it was deleted). */
export interface RecentItem {
  entry: RecentEntry;
  file: RemoteFile | null;
}

export interface CreateFolderRequest {
  accountId: string;
  parentPath: string;
  name: string;
}

export interface RenameFileRequest {
  accountId: string;
  path: string;
  newName: string;
}

export interface UploadFileMeta {
  name: string;
  size: number;
  type?: string;
  /** Actual browser File for real uploads; ignored by the in-memory mock. */
  rawFile?: File;
}

export interface UploadFilesRequest {
  accountId: string;
  parentPath: string;
  files: UploadFileMeta[];
}

export interface FileFlagRequest extends FileRef {
  pinned?: boolean;
  favorite?: boolean;
}

export interface DownloadResult {
  fileName: string;
  size: number;
  /** True in the browser demo, where no real bytes are written. */
  simulated: boolean;
}

export interface FileDataResult {
  /** Base64-encoded file bytes (bounded read); empty in the browser demo. */
  data: string;
  mimeType: string;
  size: number;
}

export interface OpenResult {
  ok: boolean;
  /** Toast-worthy hint from the host, e.g. which native player was used. */
  message?: string;
  /** Local verified copy handed to the OS handler. */
  localPath?: string;
}

/** One candidate app in an "Open with" list. */
export interface OpenWithApp {
  id: string;
  label: string;
}

export interface ClearCacheRequest {
  kind: 'thumbnails' | 'content' | 'all';
}

export interface AddAccountRequest {
  provider: string;
  name: string;
  /** Non-secret + secret values entered in the wizard. Never persisted by the mock. */
  fields: Record<string, string>;
}

export interface CreateMountRequest {
  scope: string;
  mode: MountMode;
  /** Optional override; defaults to the suggestion. */
  location?: string;
}

export interface MountSuggestion {
  location: string;
  resolvedMode: MountRecordMode;
  kind: 'path' | 'url';
  hint: string;
}

export interface CallRequest {
  method: string;
  payload: unknown;
}

/* ------------------------------------------------------------------ */
/* The API interface                                                   */
/* ------------------------------------------------------------------ */

export interface SkyApi {
  readonly kind: 'mock' | 'wails';

  /* Platform & settings */
  getPlatformInfo(): Promise<PlatformInfo>;
  getSettings(): Promise<Settings>;
  updateSettings(patch: Partial<Settings>): Promise<Settings>;

  /* Accounts */
  listProviders(): Promise<ProviderSpec[]>;
  listAccounts(): Promise<Account[]>;
  addAccount(req: AddAccountRequest): Promise<Account>;
  removeAccount(req: { accountId: string }): Promise<void>;

  /* Files */
  listDir(req: ListDirRequest): Promise<ListDirResult>;
  searchFiles(req: SearchRequest): Promise<RemoteFile[]>;
  listFavorites(): Promise<RemoteFile[]>;
  listRecent(): Promise<RecentItem[]>;
  clearRecent(): Promise<void>;
  createFolder(req: CreateFolderRequest): Promise<RemoteFile>;
  renameFile(req: RenameFileRequest): Promise<RemoteFile>;
  deleteFile(req: FileRef): Promise<void>;
  uploadFiles(req: UploadFilesRequest): Promise<RemoteFile[]>;
  setPinned(req: FileFlagRequest): Promise<RemoteFile>;
  setFavorite(req: FileFlagRequest): Promise<RemoteFile>;
  downloadFile(req: FileRef): Promise<DownloadResult>;
  /** Bounded inline read (≤4 MiB) used to render PDF/image/audio in-app. */
  readFileData(req: FileRef): Promise<FileDataResult>;
  openFile(req: FileRef & { mode: 'open' | 'edit'; app?: string }): Promise<OpenResult>;
  listOpenWithApps(req: FileRef): Promise<OpenWithApp[]>;
  /** Records a recent entry for a file action performed by the UI. */
  recordRecent(req: FileRef & { action: string }): Promise<void>;

  /* Cache */
  getCacheStats(): Promise<CacheStats>;
  clearCache(req: ClearCacheRequest): Promise<CacheStats>;

  /* Mounts */
  listMounts(): Promise<MountRecord[]>;
  suggestMountLocation(req: CreateMountRequest): Promise<MountSuggestion>;
  createMount(req: CreateMountRequest): Promise<MountRecord>;
  /** Stops a live mount; its saved configuration is kept for a later remount. */
  unmountMount(req: { id: string }): Promise<void>;
  listMountConfigs(): Promise<MountConfig[]>;
  /** Starts the mount saved in the given configuration. */
  startMountConfig(req: { id: string }): Promise<MountRecord>;
  /** Deletes a saved mount configuration (local setup only; never cloud files). */
  deleteMountConfig(req: { id: string }): Promise<void>;
  /** Updates a saved (unmounted) mount configuration's mode/location. */
  updateMountConfig(req: { id: string; mode: MountMode; location?: string }): Promise<MountConfig>;

  /* Transfers */
  listTransfers(limit?: number): Promise<TransferRecord[]>;
  getTransferSummary(): Promise<TransferSummary>;
  clearTransferHistory(): Promise<void>;
  pauseTransfer(req: { id: string }): Promise<void>;
  resumeTransfer(req: { id: string }): Promise<void>;
  cancelTransfer(req: { id: string }): Promise<void>;
  /** Resumes (restart=false) or restarts (restart=true) a failed/canceled transfer. */
  retryTransfer(req: { id: string; restart: boolean }): Promise<void>;

  /* Data lifecycle */
  removeLocalData(): Promise<void>;
}

/** Error carrying a stable machine-readable code ("locked", "exists", ...). */
export class ApiError extends Error {
  code: string;
  constructor(code: string, message: string) {
    super(message);
    this.name = 'ApiError';
    this.code = code;
  }
}

/* ------------------------------------------------------------------ */
/* Small shared helpers                                                */
/* ------------------------------------------------------------------ */

/** Stable key for a file across accounts. */
export function fileKey(file: Pick<RemoteFile, 'accountId' | 'path'>): string {
  return `${file.accountId}:${file.path}`;
}

/** Unified VFS path: "/<alias><remote path>" — accountName holds the alias. */
export function unifiedPath(file: Pick<RemoteFile, 'accountName' | 'path'>): string {
  const alias = file.accountName.replace(/^\/+|\/+$/g, '');
  if (file.path === '/' || file.path === '') return `/${alias}`;
  return `/${alias}${file.path.startsWith('/') ? '' : '/'}${file.path}`;
}

export function parentPath(path: string): string {
  if (!path || path === '/') return '/';
  const idx = path.lastIndexOf('/');
  return idx <= 0 ? '/' : path.slice(0, idx);
}

export function baseName(path: string): string {
  if (!path || path === '/') return '';
  const idx = path.lastIndexOf('/');
  return idx < 0 ? path : path.slice(idx + 1);
}

export function joinPath(parent: string, name: string): string {
  if (!parent || parent === '/') return `/${name}`;
  return `${parent.replace(/\/+$/, '')}/${name}`;
}

/* ------------------------------------------------------------------ */
/* Backend selection                                                   */
/* ------------------------------------------------------------------ */

/**
 * Decide which backend the UI talks to.
 *
 * - Production Wails builds serve the embedded frontend from a custom scheme
 *   (wails://) or wails.localhost → real SkyFiles Engine adapter.
 * - The plain browser dev server (127.0.0.1:9245) → rich in-memory mock.
 * - Force either side with ?mock=1 or ?wails=1 for design reviews/debugging.
 */
export function selectApi(): SkyApi {
  if (typeof window !== 'undefined') {
    const q = new URLSearchParams(window.location.search);
    if (q.get('mock') === '1') return mockApi;
    const proto = window.location.protocol;
    const host = window.location.hostname;
    const localDev = (host === '127.0.0.1' || host === 'localhost') && (proto === 'http:' || proto === 'https:');
    const w = window as unknown as {
      wails?: unknown;
      _wails?: unknown;
      go?: { main?: { AppService?: { Call?: unknown } } };
    };
    const hostPresent = Boolean(w.go?.main?.AppService?.Call || w.wails || w._wails);
    if (q.get('wails') === '1' || hostPresent || (!localDev && proto !== 'file:')) {
      return createWailsApi();
    }
  }
  return mockApi;
}

/** The active backend adapter used by every component. */
export const api: SkyApi = selectApi();
