/**
 * Browser-demo seed data. Everything here is fake, local and in-memory — no
 * credentials are stored, no network requests are made.
 */
import type {
  Account,
  CacheStats,
  FieldSpec,
  FileLock,
  MountConfig,
  MountRecord,
  PlaybackInfo,
  PreviewArt,
  PreviewSpec,
  ProviderSpec,
  RecentEntry,
  RemoteFile,
  Settings,
  TransferRecord,
} from '../api';
import { parseClock } from '../lib/format';

export const APP_VERSION = '0.1.0';
export const APP_AUTHOR = 'fried0onion';
export const APP_TAGLINE = 'Every cloud, one sky.';

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

/** ISO timestamp relative to now (evaluated once at module load). */
const NOW = Date.now();
export const ago = (ms: number): string => new Date(NOW - ms).toISOString();

export const KB = (n: number): number => Math.round(n * 1024);
export const MB = (n: number): number => Math.round(n * 1024 * 1024);
export const GB = (n: number): number => Math.round(n * 1024 * 1024 * 1024);

/* ------------------------------------------------------------------ */
/* Providers                                                           */
/* ------------------------------------------------------------------ */

const f = (
  key: string,
  label: string,
  type: FieldSpec['type'],
  extra: Partial<FieldSpec> = {},
): FieldSpec => ({ key, label, type, required: false, ...extra });

export const PROVIDER_SPECS: ProviderSpec[] = [
  {
    id: 'gdrive',
    name: 'Google Drive',
    description: 'Docs, Sheets, Photos and shared drives from a personal or Workspace account.',
    color: '#1A73E8',
    glyph: 'gdrive',
    oauth: true,
    fields: [
      f('account', 'Google account', 'text', {
        placeholder: 'you@gmail.com',
        help: 'Optional — leave blank to choose the account in your browser during sign-in.',
      }),
      f('clientId', 'OAuth client ID', 'text', {
        placeholder: 'Optional — bring your own Google Cloud client',
        help: 'Only needed for managed Workspace deployments with their own consent screen.',
      }),
      f('clientSecret', 'OAuth client secret', 'secret', { secret: true, placeholder: 'Optional' }),
    ],
  },
  {
    id: 'dropbox',
    name: 'Dropbox',
    description: 'Your Dropbox files, shared folders and Paper docs in one place.',
    color: '#0061FF',
    glyph: 'dropbox',
    oauth: true,
    fields: [
      f('account', 'Dropbox account', 'text', {
        placeholder: 'you@example.com',
        help: 'Optional — you can pick the account in the browser when Dropbox opens.',
      }),
      f('appKey', 'App key', 'text', { placeholder: 'Optional — your own Dropbox app key' }),
      f('appSecret', 'App secret', 'secret', { secret: true, placeholder: 'Optional' }),
    ],
  },
  {
    id: 'onedrive',
    name: 'OneDrive',
    description: 'Personal OneDrive, OneDrive for Business and SharePoint document libraries.',
    color: '#0F6CBD',
    glyph: 'onedrive',
    oauth: true,
    fields: [
      f('account', 'Microsoft account', 'text', {
        placeholder: 'you@outlook.com',
        help: 'Optional — Microsoft will ask you to sign in from the browser.',
      }),
      f('tenant', 'Account type', 'choice', {
        default: 'common',
        choices: [
          { value: 'common', label: 'Personal + work accounts' },
          { value: 'consumers', label: 'Personal accounts only' },
          { value: 'organizations', label: 'Work / school accounts only' },
        ],
      }),
    ],
  },
  {
    id: 's3',
    name: 'Amazon S3 & compatible',
    description: 'AWS S3, Cloudflare R2, Backblaze B2, MinIO and any S3-compatible object store.',
    color: '#E8730C',
    glyph: 's3',
    fields: [
      f('endpoint', 'Endpoint URL', 'url', {
        required: true,
        placeholder: 'https://s3.eu-central-1.amazonaws.com',
        help: 'Use the provider’s S3 API endpoint, e.g. https://<account>.r2.cloudflarestorage.com.',
      }),
      f('region', 'Region', 'text', { required: true, default: 'us-east-1', placeholder: 'us-east-1' }),
      f('bucket', 'Bucket', 'text', { required: true, placeholder: 'studio-archive' }),
      f('prefix', 'Key prefix', 'text', { placeholder: 'Optional — e.g. projects/2026/' }),
      f('accessKeyId', 'Access key ID', 'text', { required: true, placeholder: 'AKIAIOSFODNN7EXAMPLE' }),
      f('secretAccessKey', 'Secret access key', 'secret', { required: true, secret: true, placeholder: '••••••••••••••••••••' }),
    ],
  },
  {
    id: 'webdav',
    name: 'WebDAV / Nextcloud',
    description: 'Nextcloud, ownCloud, Synology, Fastmail files or any WebDAV-compatible server.',
    color: '#0D9488',
    glyph: 'webdav',
    fields: [
      f('url', 'WebDAV URL', 'url', {
        required: true,
        placeholder: 'https://cloud.example.com/remote.php/dav/files/alex/',
        help: 'The full collection URL, including the remote.php/dav path for Nextcloud.',
      }),
      f('username', 'Username', 'text', { required: true, placeholder: 'alex' }),
      f('password', 'Password / app password', 'secret', {
        required: true,
        secret: true,
        placeholder: '••••••••••••',
        help: 'An app password is strongly recommended if your server supports them.',
      }),
    ],
  },
  {
    id: 'local',
    name: 'Local or NAS folder',
    description: 'A folder on this computer, an external drive or a mounted network share.',
    color: '#64748B',
    glyph: 'local',
    fields: [
      f('root', 'Folder path', 'path', {
        required: true,
        placeholder: '~/Documents or \\\\nas\\studio',
        help: 'SkyFiles keeps the folder where it is — nothing is uploaded anywhere.',
      }),
      f('readOnly', 'Access mode', 'choice', {
        default: 'readwrite',
        choices: [
          { value: 'readwrite', label: 'Read & write' },
          { value: 'readonly', label: 'Read only' },
        ],
      }),
    ],
  },
  {
    id: 'demo',
    name: 'Demo cloud',
    description: 'Explore SkyFiles with a small sample workspace. No account, no credentials, no network.',
    color: '#0EA5E9',
    glyph: 'sparkles',
    fields: [],
  },
];

export const SECRET_FIELD_KEYS = new Set([
  'clientSecret',
  'appSecret',
  'secretAccessKey',
  'password',
]);

/* ------------------------------------------------------------------ */
/* Accounts                                                            */
/* ------------------------------------------------------------------ */

export const SEED_ACCOUNTS: Account[] = [
  {
    id: 'acc-gdrive',
    provider: 'gdrive',
    name: 'Google Drive',
    alias: 'Google Drive',
    config: { account: 'alex@skyfiles.app' },
    createdAt: ago(420 * DAY),
  },
  {
    id: 'acc-dropbox',
    provider: 'dropbox',
    name: 'Dropbox',
    alias: 'Dropbox',
    config: { account: 'alex@skyfiles.app' },
    createdAt: ago(310 * DAY),
  },
  {
    id: 'acc-onedrive',
    provider: 'onedrive',
    name: 'OneDrive',
    alias: 'OneDrive',
    config: { account: 'alex@outlook.com', tenant: 'common' },
    createdAt: ago(180 * DAY),
  },
  {
    id: 'acc-s3',
    provider: 's3',
    name: 'Studio Archive',
    alias: 'Studio Archive',
    config: {
      endpoint: 'https://s3.eu-central-1.amazonaws.com',
      region: 'eu-central-1',
      bucket: 'skyfiles-studio-archive',
    },
    createdAt: ago(96 * DAY),
  },
  {
    id: 'acc-local',
    provider: 'local',
    name: 'MacBook Pro',
    alias: 'MacBook Pro',
    config: { root: '~/SkyFiles/Local' },
    createdAt: ago(30 * DAY),
  },
];

/* ------------------------------------------------------------------ */
/* File kind inference (also used for simulated uploads)               */
/* ------------------------------------------------------------------ */

export interface InferredMeta {
  kind: string;
  mime: string;
  art: PreviewArt;
  preset?: string;
}

export function inferFileMeta(name: string): InferredMeta {
  const ext = name.includes('.') ? name.toLowerCase().split('.').pop() ?? '' : '';
  switch (ext) {
    case 'pdf':
      return { kind: 'PDF document', mime: 'application/pdf', art: 'document' };
    case 'png':
      return { kind: 'PNG image', mime: 'image/png', art: 'image', preset: 'scenic' };
    case 'jpg':
    case 'jpeg':
      return { kind: 'JPEG image', mime: 'image/jpeg', art: 'image', preset: 'scenic' };
    case 'webp':
    case 'gif':
    case 'heic':
      return { kind: `${ext.toUpperCase()} image`, mime: `image/${ext}`, art: 'image', preset: 'scenic' };
    case 'svg':
      return { kind: 'SVG vector', mime: 'image/svg+xml', art: 'design', preset: 'shape' };
    case 'mp4':
      return { kind: 'MP4 video', mime: 'video/mp4', art: 'video', preset: 'generic' };
    case 'mov':
      return { kind: 'QuickTime movie', mime: 'video/quicktime', art: 'video', preset: 'generic' };
    case 'webm':
      return { kind: 'WebM video', mime: 'video/webm', art: 'video', preset: 'generic' };
    case 'xlsx':
    case 'xls':
      return { kind: 'Excel spreadsheet', mime: 'application/vnd.ms-excel', art: 'spreadsheet', preset: 'xlsx' };
    case 'csv':
      return { kind: 'CSV file', mime: 'text/csv', art: 'spreadsheet', preset: 'csv' };
    case 'docx':
    case 'doc':
    case 'odt':
      return { kind: 'Word document', mime: 'application/msword', art: 'document' };
    case 'pptx':
    case 'key':
      return { kind: 'Presentation', mime: 'application/vnd.ms-powerpoint', art: 'slides', preset: 'slides' };
    case 'md':
      return { kind: 'Markdown', mime: 'text/markdown', art: 'text', preset: 'md' };
    case 'txt':
      return { kind: 'Plain text', mime: 'text/plain', art: 'text', preset: 'txt' };
    case 'json':
      return { kind: 'JSON', mime: 'application/json', art: 'code', preset: 'json' };
    case 'html':
    case 'css':
    case 'js':
    case 'ts':
    case 'tsx':
      return { kind: `${ext.toUpperCase()} source`, mime: 'text/plain', art: 'code', preset: ext };
    case 'zip':
      return { kind: 'ZIP archive', mime: 'application/zip', art: 'archive', preset: 'zip' };
    case 'dmg':
      return { kind: 'Disk image', mime: 'application/x-apple-diskimage', art: 'archive', preset: 'dmg' };
    case 'wav':
    case 'mp3':
    case 'flac':
      return { kind: 'Audio', mime: 'audio/mpeg', art: 'audio', preset: 'audio' };
    default:
      return {
        kind: ext ? `${ext.toUpperCase()} file` : 'File',
        mime: 'application/octet-stream',
        art: 'none',
      };
  }
}

/* ------------------------------------------------------------------ */
/* Seeded filesystem                                                   */
/* ------------------------------------------------------------------ */

interface SeedEntry {
  accountId: string;
  path: string;
  isDir?: boolean;
  size?: number;
  ago: number;
  art?: PreviewArt;
  preset?: string;
  kind?: string;
  duration?: string;
  pages?: number;
  text?: string;
  favorite?: boolean;
  pinned?: boolean;
  lock?: FileLock;
  extra?: Record<string, string>;
}

const LOCK_MOUNTED_READ: FileLock = {
  mode: 'read',
  surface: 'mounted-drive',
  label: 'Opened in mounted drive — read only',
  owner: 'QuickTime Player',
  since: ago(14 * MIN),
};

const LOCK_EDITING: FileLock = {
  mode: 'write',
  surface: 'skyfiles',
  label: 'Editing in SkyFiles',
  owner: 'SkyFiles',
  since: ago(26 * MIN),
};

const NOTES_MD = `# Weekly notes

## Priorities
- Ship on-demand hydration for S3 and WebDAV
- Finish the mount-only tray flow
- Review 720p thumbnail quality on HEIC photos

## Decisions
- One local 720p thumbnail per file, reused by grid and preview
- Hot cache retention stays at 14 days by default
- Mounts keep running in the tray after the window closes

## Open questions
- Should WebDAV fallback be offered automatically when macFUSE is missing?
- Do we need per-cloud upload limits in the UI?
`;

const CHECKLIST_MD = `# Onboarding checklist

- [x] Install SkyFiles Engine
- [x] Connect Google Drive and Dropbox
- [ ] Install WinFsp (Windows) or macFUSE (macOS)
- [ ] Mount all clouds as a drive
- [ ] Pin the brand assets folder for offline access
`;

const CLIENT_ONBOARDING_MD = `# Client onboarding — Skylight

1. Send the brand questionnaire
2. Share the project folder from Dropbox
3. Schedule the kickoff call
4. Collect asset access before week one

**Owner:** Alex · **Kickoff:** March 4
`;

const WEEKLY_NOTES_MD = `# Meeting notes — weekly

## Shipped
- On-demand file hydration in the browsing view
- Faster cache breakdown in Storage settings

## In progress
- Mount dialog redesign with automatic mode selection

## Next
- WebDAV share links
- Windows 11 Mica titlebar polish

_Action items are tracked in the shared project board._
`;

const SCRATCH_MD = `# Scratchpad

- compare thumbnail sizes at 1280×720 and 640×360
- ask fried0onion about tray icon states
- try one more wallpaper gradient for the Linux skin

idea: breadcrumb could show the cached state per segment
`;

const INTERVIEW_MD = `# Interview plan — frontend engineer

1. Warm-up: walk through a recent UI you are proud of
2. Design exercise: offline states in a file browser
3. Pairing: add a preview pane to a grid using React
4. Questions from the candidate

Keep it conversational. Look for taste and clarity.
`;

const README_MD = `# Skylight website

Static marketing site for the Skylight product launch.

- index.html — single page layout
- styles.css — typography, grid and palette
- app.js — light interactions and analytics hooks

Deploy by syncing this folder to the Dropbox site bucket.
`;

const COLOR_TOKENS_JSON = `{
  "color": {
    "sky": { "500": "#0EA5E9", "600": "#0284C7", "900": "#0C4A6E" },
    "ink": { "900": "#0B1220", "600": "#475569" },
    "sunrise": { "300": "#FDBA74", "400": "#FB923C" }
  },
  "radius": { "card": 14, "control": 10 },
  "blur": { "chrome": 36, "overlay": 28 }
}`;

const INDEX_HTML = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <title>Skylight — files from every cloud</title>
    <link rel="stylesheet" href="styles.css" />
  </head>
  <body>
    <main class="hero">
      <h1>Every cloud, one sky.</h1>
      <p>Connect the tools your team already uses.</p>
    </main>
    <script src="app.js" type="module"></script>
  </body>
</html>`;

/** Deterministic demo media analysis for the browser mock backend. */
export function videoPlaybackFor(name: string, path: string, durationHint?: string): PlaybackInfo {
  const lower = name.toLowerCase();
  if (lower.endsWith('.mov') || lower.includes('brand-film')) {
    const film = lower.includes('brand-film');
    return {
      path,
      container: 'QuickTime MOV',
      videoCodec: film ? 'ProRes 422 HQ' : 'HEVC',
      audioCodec: film ? 'PCM 24-bit' : 'AAC',
      width: film ? 3840 : 1920,
      height: film ? 2160 : 1080,
      durationSec: parseClock(durationHint) || (film ? 228 : 96),
      bitrate: film ? 148_000_000 : 18_400_000,
      subtitleStreams: 0,
      audioStreams: film ? 2 : 1,
      webViewCompatible: false,
      recommendedEngine: 'transcode',
      reason: film
        ? 'ProRes in a QuickTime container can’t decode in the embedded WebView — SkyFiles transcodes to H.264/AAC in-app.'
        : 'This QuickTime movie isn’t WebView-compatible — SkyFiles transcodes locally in-app.',
    };
  }
  const isTeaser = lower.includes('teaser');
  const isWebm = lower.endsWith('.webm');
  return {
    path,
    container: isWebm ? 'WebM' : 'MP4',
    videoCodec: isWebm ? 'VP9' : 'H.264 (AVC)',
    audioCodec: isWebm ? 'Opus' : 'AAC',
    width: 1920,
    height: 1080,
    durationSec: parseClock(durationHint) || (isTeaser ? 32 : 134),
    bitrate: isTeaser ? 12_000_000 : 14_800_000,
    subtitleStreams: isTeaser ? 0 : 1,
    audioStreams: 1,
    webViewCompatible: true,
    recommendedEngine: 'webview',
    reason: 'H.264 + AAC plays natively with hardware decode in the embedded WebView.',
  };
}

function seedEntryToFile(e: SeedEntry, accounts: Account[]): RemoteFile {
  const account = accounts.find((a) => a.id === e.accountId)!;
  const name = e.path.slice(e.path.lastIndexOf('/') + 1);
  if (e.isDir) {
    return {
      name,
      path: e.path,
      isDir: true,
      size: 0,
      modifiedAt: ago(e.ago),
      kind: 'Folder',
      accountId: account.id,
      accountName: account.alias,
      provider: account.provider,
      favorite: e.favorite ?? false,
      pinned: false,
      lock: null,
      preview: { art: 'folder' },
    };
  }
  const inferred = inferFileMeta(name);
  const preview: PreviewSpec = {
    art: e.art ?? inferred.art,
    preset: e.preset ?? inferred.preset,
    text: e.text,
    duration: e.duration,
    pages: e.pages,
  };
  const isVideo = preview.art === 'video';
  return {
    name,
    path: e.path,
    isDir: false,
    size: e.size ?? KB(12),
    modifiedAt: ago(e.ago),
    createdAt: ago(e.ago + 3 * DAY),
    mimeType: inferred.mime,
    kind: e.kind ?? inferred.kind,
    accountId: account.id,
    accountName: account.alias,
    provider: account.provider,
    extra: e.extra,
    pinned: e.pinned ?? false,
    favorite: e.favorite ?? false,
    lock: e.lock ?? null,
    preview,
    ...(isVideo
      ? {
          mediaUrl: '',
          playback: videoPlaybackFor(name, e.path, e.duration),
        }
      : {}),
  };
}

const SEED_ENTRIES: SeedEntry[] = [
  /* ---------------- Google Drive ---------------- */
  { accountId: 'acc-gdrive', path: '/Documents', isDir: true, ago: 2 * HOUR },
  { accountId: 'acc-gdrive', path: '/Photos', isDir: true, ago: 5 * HOUR },
  { accountId: 'acc-gdrive', path: '/Invoices', isDir: true, ago: 9 * DAY },
  {
    accountId: 'acc-gdrive',
    path: '/Documents/Q4 Roadmap.pdf',
    size: MB(2.4),
    ago: 2 * HOUR,
    art: 'document',
    preset: 'roadmap',
    pages: 18,
    favorite: true,
    pinned: true,
  },
  {
    accountId: 'acc-gdrive',
    path: '/Documents/budget-2026.xlsx',
    size: KB(486),
    ago: DAY + 2 * HOUR,
    art: 'spreadsheet',
    preset: 'budget',
  },
  {
    accountId: 'acc-gdrive',
    path: '/Documents/notes.md',
    size: KB(12),
    ago: 3 * HOUR,
    text: NOTES_MD,
  },
  {
    accountId: 'acc-gdrive',
    path: '/Documents/Contract — Studio Lease.pdf',
    size: MB(1.2),
    ago: 12 * DAY,
    pages: 9,
  },
  {
    accountId: 'acc-gdrive',
    path: '/Documents/onboarding-checklist.md',
    size: KB(8),
    ago: 20 * DAY,
    text: CHECKLIST_MD,
  },
  {
    accountId: 'acc-gdrive',
    path: '/Photos/hero-banner.png',
    size: MB(3.8),
    ago: 5 * HOUR,
    art: 'image',
    preset: 'sky-hero',
    kind: 'PNG image',
    favorite: true,
    pinned: true,
    extra: { Dimensions: '2560 × 1440' },
  },
  {
    accountId: 'acc-gdrive',
    path: '/Photos/team-photo.jpg',
    size: MB(5.5),
    ago: 2 * DAY + 3 * HOUR,
    art: 'image',
    preset: 'team',
    kind: 'JPEG image',
    extra: { Dimensions: '4032 × 3024' },
  },
  {
    accountId: 'acc-gdrive',
    path: '/Photos/offsite-sunrise.jpg',
    size: MB(6.1),
    ago: 6 * DAY,
    art: 'image',
    preset: 'sunrise',
    kind: 'JPEG image',
    pinned: true,
    extra: { Dimensions: '3840 × 2160' },
  },
  {
    accountId: 'acc-gdrive',
    path: '/Photos/logo-mark.svg',
    size: KB(48),
    ago: 8 * DAY,
    art: 'design',
    preset: 'logo',
  },
  {
    accountId: 'acc-gdrive',
    path: '/Photos/press-kit.zip',
    size: MB(84),
    ago: 15 * DAY,
  },
  {
    accountId: 'acc-gdrive',
    path: '/Invoices/invoice-2026-014.pdf',
    size: KB(214),
    ago: 9 * DAY,
    pages: 2,
  },
  {
    accountId: 'acc-gdrive',
    path: '/Invoices/invoice-2026-013.pdf',
    size: KB(198),
    ago: 39 * DAY,
    pages: 2,
  },

  /* ---------------- Dropbox ---------------- */
  { accountId: 'acc-dropbox', path: '/Projects', isDir: true, ago: 6 * HOUR },
  { accountId: 'acc-dropbox', path: '/Projects/skylight-website', isDir: true, ago: DAY },
  { accountId: 'acc-dropbox', path: '/Design Assets', isDir: true, ago: 4 * HOUR, favorite: true },
  {
    accountId: 'acc-dropbox',
    path: '/Projects/skylight-website/index.html',
    size: KB(18),
    ago: DAY,
    art: 'code',
    preset: 'html',
    text: INDEX_HTML,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Projects/skylight-website/styles.css',
    size: KB(42),
    ago: DAY + 40 * MIN,
    art: 'code',
    preset: 'css',
    text: `:root {\n  --sky-500: #0ea5e9;\n  --ink-900: #0b1220;\n  --radius-card: 14px;\n}\n\n.hero {\n  display: grid;\n  place-items: center;\n  min-height: 80vh;\n  background: linear-gradient(180deg, #e0f2fe, #ffffff 70%);\n}\n\n.hero h1 {\n  font-size: clamp(2.5rem, 6vw, 4.5rem);\n  letter-spacing: -0.03em;\n}`,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Projects/skylight-website/app.js',
    size: KB(27),
    ago: DAY + 2 * HOUR,
    art: 'code',
    preset: 'js',
    text: `const header = document.querySelector('.hero');\nconst reduceMotion = window.matchMedia('(prefers-reduced-motion: reduce)');\n\nlet lastScroll = 0;\nwindow.addEventListener('scroll', () => {\n  const y = window.scrollY;\n  header.style.setProperty('--parallax', reduceMotion.matches ? '0' : \`\${y * 0.08}px\`);\n  lastScroll = y;\n}, { passive: true });`,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Projects/skylight-website/README.md',
    size: KB(6),
    ago: 2 * DAY,
    text: README_MD,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Projects/client-onboarding.md',
    size: KB(14),
    ago: 6 * HOUR,
    text: CLIENT_ONBOARDING_MD,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Projects/roadmap-q1.pdf',
    size: KB(840),
    ago: 4 * DAY,
    pages: 6,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Design Assets/Brand Guidelines.pdf',
    size: MB(8.4),
    ago: 4 * HOUR,
    art: 'document',
    preset: 'brand-cover',
    pages: 32,
    favorite: true,
    pinned: true,
    lock: LOCK_EDITING,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Design Assets/design-system-board.png',
    size: MB(4.1),
    ago: DAY + 3 * HOUR,
    art: 'image',
    preset: 'workspace',
    kind: 'PNG image',
    pinned: true,
    extra: { Dimensions: '3200 × 1800' },
  },
  {
    accountId: 'acc-dropbox',
    path: '/Design Assets/icon-set.zip',
    size: MB(2.2),
    ago: 7 * DAY,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Design Assets/typography-specimen.pdf',
    size: MB(3.1),
    ago: 11 * DAY,
    art: 'document',
    preset: 'type-cover',
    pages: 14,
  },
  {
    accountId: 'acc-dropbox',
    path: '/Design Assets/color-tokens.json',
    size: KB(6),
    ago: 7 * DAY,
    pinned: true,
    text: COLOR_TOKENS_JSON,
  },

  /* ---------------- OneDrive ---------------- */
  { accountId: 'acc-onedrive', path: '/Documents', isDir: true, ago: 4 * HOUR },
  { accountId: 'acc-onedrive', path: '/Photos', isDir: true, ago: DAY + 2 * HOUR },
  { accountId: 'acc-onedrive', path: '/Photos/Screenshots', isDir: true, ago: 3 * DAY },
  {
    accountId: 'acc-onedrive',
    path: '/Documents/Meeting Notes — Weekly.md',
    size: KB(9),
    ago: 5 * HOUR,
    text: WEEKLY_NOTES_MD,
  },
  {
    accountId: 'acc-onedrive',
    path: '/Documents/Expense Report Q4.xlsx',
    size: KB(132),
    ago: 3 * DAY,
    art: 'spreadsheet',
    preset: 'expense',
  },
  {
    accountId: 'acc-onedrive',
    path: '/Documents/Product Brief.docx',
    size: KB(96),
    ago: 8 * DAY,
    art: 'document',
    preset: 'brief',
  },
  {
    accountId: 'acc-onedrive',
    path: '/Photos/alps-trip.jpg',
    size: MB(7.3),
    ago: 2 * DAY,
    art: 'image',
    preset: 'mountain',
    kind: 'JPEG image',
    favorite: true,
    extra: { Dimensions: '6000 × 4000' },
  },
  {
    accountId: 'acc-onedrive',
    path: '/Photos/birthday-dinner.jpg',
    size: MB(4.4),
    ago: 10 * DAY,
    art: 'image',
    preset: 'harbor',
    kind: 'JPEG image',
  },
  {
    accountId: 'acc-onedrive',
    path: '/Photos/Screenshots/skyfiles-mounts.png',
    size: KB(620),
    ago: 3 * DAY,
    art: 'image',
    preset: 'ui-shot',
    kind: 'PNG image',
  },

  /* ---------------- Studio Archive (S3) ---------------- */
  { accountId: 'acc-s3', path: '/Videos', isDir: true, ago: HOUR },
  { accountId: 'acc-s3', path: '/Masters', isDir: true, ago: 6 * DAY },
  { accountId: 'acc-s3', path: '/Archive', isDir: true, ago: 22 * DAY },
  {
    accountId: 'acc-s3',
    path: '/Videos/product-demo.mp4',
    size: MB(248),
    ago: HOUR,
    art: 'video',
    preset: 'product-demo',
    duration: '2:14',
    kind: 'MP4 video',
    lock: LOCK_MOUNTED_READ,
  },
  {
    accountId: 'acc-s3',
    path: '/Videos/launch-teaser.mp4',
    size: MB(96),
    ago: 5 * DAY,
    art: 'video',
    preset: 'teaser',
    duration: '0:32',
    kind: 'MP4 video',
  },
  {
    accountId: 'acc-s3',
    path: '/Masters/brand-film.mov',
    size: GB(4.2),
    ago: 6 * DAY,
    art: 'video',
    preset: 'film',
    duration: '3:48',
    kind: 'QuickTime movie',
  },
  {
    accountId: 'acc-s3',
    path: '/Masters/hero-banner-print.tiff',
    size: MB(182),
    ago: 12 * DAY,
    art: 'image',
    preset: 'sky-hero',
    kind: 'TIFF image',
  },
  {
    accountId: 'acc-s3',
    path: '/Archive/2025-raw-footage.zip',
    size: GB(12.8),
    ago: 22 * DAY,
  },
  {
    accountId: 'acc-s3',
    path: '/Archive/backup-catalog.csv',
    size: MB(2.4),
    ago: 22 * DAY,
    art: 'spreadsheet',
    preset: 'csv',
  },
  {
    accountId: 'acc-s3',
    path: '/Archive/asset-licenses.pdf',
    size: KB(640),
    ago: 30 * DAY,
    pages: 4,
  },

  /* ---------------- MacBook Pro (local) ---------------- */
  { accountId: 'acc-local', path: '/Desktop', isDir: true, ago: 2 * HOUR },
  { accountId: 'acc-local', path: '/Downloads', isDir: true, ago: 5 * HOUR },
  { accountId: 'acc-local', path: '/Wallpapers', isDir: true, ago: 8 * DAY },
  {
    accountId: 'acc-local',
    path: '/Desktop/scratch.md',
    size: KB(3),
    ago: 2 * HOUR,
    text: SCRATCH_MD,
  },
  {
    accountId: 'acc-local',
    path: '/Desktop/interview-questions.md',
    size: KB(7),
    ago: DAY,
    text: INTERVIEW_MD,
  },
  {
    accountId: 'acc-local',
    path: '/Downloads/SkyFiles-0.1.0.dmg',
    size: MB(42),
    ago: 5 * HOUR,
    art: 'archive',
    preset: 'dmg',
    kind: 'Disk image',
  },
  {
    accountId: 'acc-local',
    path: '/Downloads/skyfiles-logo-draft.png',
    size: KB(840),
    ago: 2 * DAY,
    art: 'image',
    preset: 'logo-draft',
    kind: 'PNG image',
  },
  {
    accountId: 'acc-local',
    path: '/Downloads/invoice-scan.pdf',
    size: KB(310),
    ago: 13 * DAY,
  },
  {
    accountId: 'acc-local',
    path: '/Wallpapers/aurora-ridge.png',
    size: MB(8.2),
    ago: 8 * DAY,
    art: 'image',
    preset: 'aurora',
    kind: 'PNG image',
  },
  {
    accountId: 'acc-local',
    path: '/Wallpapers/desert-dunes.jpg',
    size: MB(3.1),
    ago: 18 * DAY,
    art: 'image',
    preset: 'dunes',
    kind: 'JPEG image',
  },
];

export function createSeedFiles(): RemoteFile[] {
  return SEED_ENTRIES.map((e) => seedEntryToFile(e, SEED_ACCOUNTS));
}

/* ------------------------------------------------------------------ */
/* Recent activity                                                     */
/* ------------------------------------------------------------------ */

export const SEED_RECENT: RecentEntry[] = [
  {
    path: '/Studio Archive/Videos/product-demo.mp4',
    accountId: 'acc-s3',
    name: 'product-demo.mp4',
    action: 'opened',
    at: ago(12 * MIN),
  },
  {
    path: '/Google Drive/Documents/notes.md',
    accountId: 'acc-gdrive',
    name: 'notes.md',
    action: 'edited',
    at: ago(48 * MIN),
  },
  {
    path: '/Google Drive/Photos/hero-banner.png',
    accountId: 'acc-gdrive',
    name: 'hero-banner.png',
    action: 'previewed',
    at: ago(2 * HOUR + 10 * MIN),
  },
  {
    path: '/Google Drive/Documents/Q4 Roadmap.pdf',
    accountId: 'acc-gdrive',
    name: 'Q4 Roadmap.pdf',
    action: 'opened',
    at: ago(3 * HOUR + 5 * MIN),
  },
  {
    path: '/Dropbox/Design Assets/Brand Guidelines.pdf',
    accountId: 'acc-dropbox',
    name: 'Brand Guidelines.pdf',
    action: 'edited',
    at: ago(DAY + HOUR),
  },
  {
    path: '/Google Drive/Photos/team-photo.jpg',
    accountId: 'acc-gdrive',
    name: 'team-photo.jpg',
    action: 'opened',
    at: ago(DAY + 4 * HOUR),
  },
  {
    path: '/OneDrive/Photos/alps-trip.jpg',
    accountId: 'acc-onedrive',
    name: 'alps-trip.jpg',
    action: 'previewed',
    at: ago(2 * DAY + 2 * HOUR),
  },
  {
    path: '/Google Drive/Documents/budget-2026.xlsx',
    accountId: 'acc-gdrive',
    name: 'budget-2026.xlsx',
    action: 'downloaded',
    at: ago(3 * DAY + 3 * HOUR),
  },
];

/* ------------------------------------------------------------------ */
/* Transfers (live activity + history)                                 */
/* ------------------------------------------------------------------ */

const SHA_HERO_BANNER =
  '9f2c8a1b4e7d6c5a0b3f1e2d4c6b8a9f9f2c8a1b4e7d6c5a0b3f1e2d4c6b8a9f';
const SHA_BRAND_GUIDELINES =
  'b7e1d4c9a2f6038e5d1c9b7a4f2e6d80b7e1d4c9a2f6038e5d1c9b7a4f2e6d80';

export function createSeedTransfers(nowMs = Date.now()): TransferRecord[] {
  const now = new Date(nowMs).toISOString();
  const at = (msAgo: number): string => new Date(nowMs - msAgo).toISOString();
  const speed = (mbPerSec: number): number => Math.round(mbPerSec * MB(1));

  return [
    /* ---------------- Active ---------------- */
    {
      id: 'tr-upload-product-demo',
      kind: 'upload',
      accountId: 'acc-s3',
      accountName: 'Studio Archive',
      remotePath: '/Videos/product-demo.mp4',
      name: 'product-demo.mp4',
      localPath: '~/Movies/product-demo.mp4',
      totalBytes: MB(248),
      transferredBytes: Math.round(MB(248) * 0.62),
      bytesPerSecond: speed(3.2),
      protocol: 'Multipart',
      status: 'running',
      resumed: true,
      startedAt: at(96_000),
      updatedAt: now,
    },
    {
      id: 'tr-download-brand-film',
      kind: 'download',
      accountId: 'acc-s3',
      accountName: 'Studio Archive',
      remotePath: '/Masters/brand-film.mov',
      name: 'brand-film.mov',
      localPath: '~/Downloads/brand-film.mov',
      totalBytes: GB(4.2),
      transferredBytes: Math.round(GB(4.2) * 0.38),
      bytesPerSecond: speed(8.4),
      protocol: 'Range',
      status: 'running',
      resumed: true,
      startedAt: at(214_000),
      updatedAt: now,
    },
    {
      id: 'tr-upload-raw-footage',
      kind: 'upload',
      accountId: 'acc-onedrive',
      accountName: 'OneDrive',
      remotePath: '/Videos/raw-footage-proxy.zip',
      name: 'raw-footage-proxy.zip',
      localPath: '~/Movies/raw-footage-proxy.zip',
      totalBytes: MB(680),
      transferredBytes: Math.round(MB(680) * 0.31),
      bytesPerSecond: 0,
      protocol: 'Resumable',
      status: 'paused',
      resumed: true,
      startedAt: at(26 * MIN),
      updatedAt: at(7 * MIN),
    },

    /* ---------------- History ---------------- */
    {
      id: 'tr-history-hero-banner',
      kind: 'download',
      accountId: 'acc-gdrive',
      accountName: 'Google Drive',
      remotePath: '/Photos/hero-banner.png',
      name: 'hero-banner.png',
      localPath: '~/Downloads/hero-banner.png',
      totalBytes: MB(3.8),
      transferredBytes: MB(3.8),
      bytesPerSecond: speed(12.4),
      protocol: 'Range',
      status: 'completed',
      verified: true,
      sha256: SHA_HERO_BANNER,
      verification: 'SHA-256 verified',
      startedAt: at(2 * HOUR + 10 * MIN),
      updatedAt: at(2 * HOUR + 9 * MIN),
      finishedAt: at(2 * HOUR + 9 * MIN),
    },
    {
      id: 'tr-history-brand-guidelines',
      kind: 'upload',
      accountId: 'acc-dropbox',
      accountName: 'Dropbox',
      remotePath: '/Design Assets/Brand Guidelines.pdf',
      name: 'Brand Guidelines.pdf',
      localPath: '~/Documents/Brand Guidelines.pdf',
      totalBytes: MB(8.4),
      transferredBytes: MB(8.4),
      bytesPerSecond: speed(4.6),
      protocol: 'Multipart',
      status: 'completed',
      verified: true,
      sha256: SHA_BRAND_GUIDELINES,
      verification: 'SHA-256 verified · multipart ETag',
      startedAt: at(4 * HOUR + 21 * MIN),
      updatedAt: at(4 * HOUR + 20 * MIN),
      finishedAt: at(4 * HOUR + 20 * MIN),
    },
    {
      id: 'tr-history-offline-copy',
      kind: 'download',
      accountId: 'acc-onedrive',
      accountName: 'OneDrive',
      remotePath: '/Archive/offline-copy.zip',
      name: 'offline-copy.zip',
      localPath: '~/Downloads/offline-copy.zip',
      totalBytes: MB(64),
      transferredBytes: Math.round(MB(64) * 0.72),
      bytesPerSecond: 0,
      protocol: 'Resumable',
      status: 'failed',
      resumed: true,
      error: 'Connection reset by peer · 3 retries exhausted; resume checkpoint kept',
      startedAt: at(DAY + 2 * HOUR),
      updatedAt: at(DAY + HOUR + 52 * MIN),
      finishedAt: at(DAY + HOUR + 52 * MIN),
    },
    {
      id: 'tr-history-press-kit',
      kind: 'download',
      accountId: 'acc-gdrive',
      accountName: 'Google Drive',
      remotePath: '/Photos/press-kit.zip',
      name: 'press-kit.zip',
      localPath: '~/Downloads/press-kit.zip',
      totalBytes: MB(84),
      transferredBytes: MB(24),
      bytesPerSecond: 0,
      protocol: 'Range',
      status: 'canceled',
      error: 'Canceled — partial cache released',
      startedAt: at(3 * DAY + 40 * MIN),
      updatedAt: at(3 * DAY + 35 * MIN),
      finishedAt: at(3 * DAY + 35 * MIN),
    },
  ];
}

/* ------------------------------------------------------------------ */
/* Mounts                                                              */
/* ------------------------------------------------------------------ */

export const SEED_MOUNTS: MountRecord[] = [
  {
    id: 'mnt-gdrive',
    scope: 'acc-gdrive',
    scopeName: 'Google Drive',
    mode: 'fuse',
    location: '~/SkyFiles/Google Drive',
    pid: 4791,
    startedAt: ago(2 * HOUR + 14 * MIN),
    status: 'live',
    configId: 'mntcfg-acc-gdrive',
  },
  {
    id: 'mnt-dropbox',
    scope: 'acc-dropbox',
    scopeName: 'Dropbox',
    mode: 'webdav',
    location: 'http://127.0.0.1:7421/dav/dropbox/',
    pid: 4902,
    username: 'skyfiles',
    token: 'sf_dav_51bd9027aa10',
    startedAt: ago(2 * HOUR + 14 * MIN),
    status: 'live',
    configId: 'mntcfg-acc-dropbox',
  },
  {
    id: 'mnt-onedrive',
    scope: 'acc-onedrive',
    scopeName: 'OneDrive',
    mode: 'webdav',
    location: 'http://127.0.0.1:7422/dav/onedrive/',
    pid: 4917,
    username: 'skyfiles',
    token: 'sf_dav_77c1d40b9e52',
    startedAt: ago(2 * HOUR + 14 * MIN),
    status: 'live',
    configId: 'mntcfg-acc-onedrive',
  },
  {
    id: 'mnt-studio',
    scope: 'acc-s3',
    scopeName: 'Studio Archive',
    mode: 'webdav',
    location: 'http://127.0.0.1:7420/dav/studio-archive/',
    pid: 4880,
    username: 'skyfiles',
    token: 'sf_dav_9f3a71c2e8b4',
    startedAt: ago(41 * MIN),
    status: 'live',
    configId: 'mntcfg-acc-s3',
  },
  {
    id: 'mnt-local',
    scope: 'acc-local',
    scopeName: 'MacBook Pro',
    mode: 'fuse',
    location: '~/SkyFiles/MacBook Pro',
    pid: 4923,
    startedAt: ago(2 * HOUR + 14 * MIN),
    status: 'live',
    configId: 'mntcfg-acc-local',
  },
];

/** Saved mount configurations, one per cloud, matching the live mounts above. */
export const SEED_MOUNT_CONFIGS: MountConfig[] = [
  {
    id: 'mntcfg-acc-gdrive',
    scope: 'acc-gdrive',
    scopeName: 'Google Drive',
    mode: 'fuse',
    target: '~/SkyFiles/Google Drive',
    createdAt: ago(26 * HOUR),
    updatedAt: ago(2 * HOUR + 14 * MIN),
  },
  {
    id: 'mntcfg-acc-dropbox',
    scope: 'acc-dropbox',
    scopeName: 'Dropbox',
    mode: 'webdav',
    createdAt: ago(6 * 24 * HOUR),
    updatedAt: ago(6 * 24 * HOUR),
  },
  {
    id: 'mntcfg-acc-onedrive',
    scope: 'acc-onedrive',
    scopeName: 'OneDrive',
    mode: 'webdav',
    createdAt: ago(6 * 24 * HOUR),
    updatedAt: ago(6 * 24 * HOUR),
  },
  {
    id: 'mntcfg-acc-s3',
    scope: 'acc-s3',
    scopeName: 'Studio Archive',
    mode: 'webdav',
    createdAt: ago(3 * 24 * HOUR),
    updatedAt: ago(41 * MIN),
  },
  {
    id: 'mntcfg-acc-local',
    scope: 'acc-local',
    scopeName: 'MacBook Pro',
    mode: 'fuse',
    target: '~/SkyFiles/MacBook Pro',
    createdAt: ago(26 * HOUR),
    updatedAt: ago(2 * HOUR + 14 * MIN),
  },
];

/* ------------------------------------------------------------------ */
/* Cache stats & settings                                              */
/* ------------------------------------------------------------------ */

export function createSeedCacheStats(root: string): CacheStats {
  const pinned = GB(2.86);
  const hot = GB(1.92);
  const stream = MB(440);
  const thumbs = MB(186);
  const staging = MB(24);
  return {
    root,
    cacheLimitBytes: GB(10),
    thumbnailLimitBytes: MB(256),
    contentBytes: pinned + hot + stream,
    hotBytes: hot,
    pinnedBytes: pinned,
    streamBytes: stream,
    thumbnailBytes: thumbs,
    stagingBytes: staging,
    totalBytes: pinned + hot + stream + thumbs + staging,
    freeBytes: GB(182),
    thumbnailCount: 1428,
    contentEntryCount: 86,
    pinnedCount: 23,
  };
}

export const DEFAULT_SETTINGS: Settings = {
  theme: 'system',
  reduceTransparency: false,
  thumbnailsEnabled: true,
  cacheLimitGB: 10,
  thumbnailLimitMB: 256,
  hotRetentionDays: 14,
  minFreeSpaceGB: 10,
  mountBasePath: '~/SkyFiles',
  startAtLogin: false,
  mountOnlyTray: true,
  videoPlayerEngine: 'auto',
};

export function dataRootFor(os: string): string {
  switch (os) {
    case 'macOS':
      return '~/Library/Application Support/SkyFiles';
    case 'windows':
      return '%APPDATA%\\SkyFiles';
    default:
      return '~/.local/share/skyfiles';
  }
}
