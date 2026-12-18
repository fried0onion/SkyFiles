const UNITS = ['B', 'KB', 'MB', 'GB', 'TB'] as const;

/** 248000000 → "248 MB", 2458000000 → "2.4 GB". */
export function formatBytes(bytes: number, opts: { precise?: boolean } = {}): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B';
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < UNITS.length - 1) {
    value /= 1024;
    unit += 1;
  }
  const precise = opts.precise ?? false;
  let digits: number;
  if (unit === 0) digits = 0;
  else if (value >= 100) digits = 0;
  else if (precise && value < 20) digits = 2;
  else digits = 1;
  const text = value.toFixed(digits);
  // Avoid "2.0 GB" → "2 GB"
  const trimmed = digits > 0 ? text.replace(/\.0+$/, '') : text;
  return `${trimmed} ${UNITS[unit]}`;
}

/** Compact storage numbers for meters: "5.4 GB", "186 MB". */
export function formatStorage(bytes: number): string {
  return formatBytes(bytes);
}

export function formatGBFromBytes(bytes: number): string {
  const gb = bytes / 1024 ** 3;
  return `${gb >= 10 ? gb.toFixed(1) : gb.toFixed(2)} GB`;
}

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

/** "just now" · "12 min ago" · "3 hr ago" · "Yesterday" · "4 days ago" · "Mar 4". */
export function relativeTime(iso: string | undefined, nowMs = Date.now()): string {
  if (!iso) return '—';
  const t = new Date(iso).getTime();
  if (Number.isNaN(t)) return '—';
  const diff = Math.max(0, nowMs - t);
  if (diff < MIN) return 'just now';
  if (diff < HOUR) return `${Math.floor(diff / MIN)} min ago`;
  if (diff < DAY) return `${Math.floor(diff / HOUR)} hr ago`;

  const d = new Date(t);
  const n = new Date(nowMs);
  const startOfToday = new Date(n.getFullYear(), n.getMonth(), n.getDate()).getTime();
  const dayDiff = Math.floor((startOfToday - new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()) / DAY);
  if (dayDiff === 1) return 'Yesterday';
  if (dayDiff < 7) return `${dayDiff} days ago`;
  return formatDateShort(t, nowMs);
}

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

function formatDateShort(ms: number, nowMs = Date.now()): string {
  const d = new Date(ms);
  const n = new Date(nowMs);
  const base = `${MONTHS[d.getMonth()]} ${d.getDate()}`;
  return d.getFullYear() === n.getFullYear() ? base : `${base}, ${d.getFullYear()}`;
}

/** "Today, 14:32" · "Yesterday, 09:15" · "Mar 4, 2026". */
export function formatDateTime(iso: string | undefined, nowMs = Date.now()): string {
  if (!iso) return '—';
  const t = new Date(iso).getTime();
  if (Number.isNaN(t)) return '—';
  const d = new Date(t);
  const n = new Date(nowMs);
  const startOfToday = new Date(n.getFullYear(), n.getMonth(), n.getDate()).getTime();
  const dayDiff = Math.floor((startOfToday - new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()) / DAY);
  const time = `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  if (dayDiff === 0) return `Today, ${time}`;
  if (dayDiff === 1) return `Yesterday, ${time}`;
  return `${formatDateShort(t, nowMs)}, ${time}`;
}

/** Duration since a mount started: "41 min" · "2 hr 14 min" · "3 days". */
export function elapsedSince(iso: string | undefined, nowMs = Date.now()): string {
  if (!iso) return '—';
  const diff = Math.max(0, nowMs - new Date(iso).getTime());
  if (diff < MIN) return 'just now';
  if (diff < HOUR) return `${Math.floor(diff / MIN)} min`;
  if (diff < DAY) {
    const h = Math.floor(diff / HOUR);
    const m = Math.floor((diff % HOUR) / MIN);
    return m > 0 ? `${h} hr ${m} min` : `${h} hr`;
  }
  const days = Math.floor(diff / DAY);
  return days === 1 ? '1 day' : `${days} days`;
}

export function pluralize(count: number, singular: string, plural = `${singular}s`): string {
  return `${count} ${count === 1 ? singular : plural}`;
}

export function dayGroup(iso: string, nowMs = Date.now()): 'Today' | 'Yesterday' | 'Earlier this week' | 'Earlier' {
  const t = new Date(iso).getTime();
  const n = new Date(nowMs);
  const startOfToday = new Date(n.getFullYear(), n.getMonth(), n.getDate()).getTime();
  const start = new Date(t);
  const startOfThatDay = new Date(start.getFullYear(), start.getMonth(), start.getDate()).getTime();
  const dayDiff = Math.round((startOfToday - startOfThatDay) / DAY);
  if (dayDiff <= 0) return 'Today';
  if (dayDiff === 1) return 'Yesterday';
  if (dayDiff < 7) return 'Earlier this week';
  return 'Earlier';
}

/** Deterministic small hash for picking mock artwork variants. */
export function hashString(value: string): number {
  let h = 2166136261;
  for (let i = 0; i < value.length; i += 1) {
    h ^= value.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}

/** Transfer bandwidth: "0 B/s" · "3.2 MB/s" · "1.4 GB/s". */
export function formatSpeed(bytesPerSecond: number): string {
  if (!Number.isFinite(bytesPerSecond) || bytesPerSecond < 1) return '0 B/s';
  return `${formatBytes(bytesPerSecond)}/s`;
}

/** Remaining transfer time: "8s" · "2m 14s" · "1h 04m". */
export function formatEta(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '—';
  const total = Math.ceil(seconds);
  if (total < 60) return `${total}s`;
  const m = Math.floor(total / 60);
  const s = total % 60;
  if (m < 60) return s > 0 ? `${m}m ${String(s).padStart(2, '0')}s` : `${m}m`;
  const h = Math.floor(m / 60);
  const rem = m % 60;
  return `${h}h ${String(rem).padStart(2, '0')}m`;
}

/** Player clock: "0:00" · "2:14" · "1:02:09". */
export function formatClock(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '0:00';
  const total = Math.floor(seconds);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) return `${h}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
  return `${m}:${String(s).padStart(2, '0')}`;
}

/** Parse a "2:14" / "1:02:09" duration hint into seconds. */
export function parseClock(value: string | undefined): number {
  if (!value) return 0;
  const parts = value.split(':').map((p) => Number(p.trim()));
  if (!parts.length || parts.some((n) => !Number.isFinite(n) || n < 0)) return 0;
  return parts.reduce((acc, n) => acc * 60 + n, 0);
}

/** Short arrow-key label per platform. */
export function modKey(skin: 'macos' | 'windows' | 'linux'): string {
  return skin === 'macos' ? '⌘' : 'Ctrl';
}

/** Convert a file name to a sensible folder name for uploads etc. */
export function titleCase(value: string): string {
  return value.replace(/\b\w/g, (c) => c.toUpperCase());
}
