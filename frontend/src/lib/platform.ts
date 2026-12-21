import type { Skin, ThemeMode } from '../api';

export const SKIN_LABEL: Record<Skin, string> = {
  macos: 'macOS',
  windows: 'Windows',
  linux: 'Linux',
};

export const SKIN_DESCRIPTION: Record<Skin, string> = {
  macos: 'Liquid Glass · translucent floating chrome and pill selections',
  windows: 'Fluent / Mica · tinted title area, 8px radii and Fluent blue',
  linux: 'Fluent-style skin over a sky-aurora backdrop with calmer surfaces',
};

export interface UiPrefs {
  platform?: Skin;
  theme?: ThemeMode;
  transparency?: boolean;
  sidebarCollapsed?: boolean;
}

const UI_KEY = 'skyfiles.ui.v1';

export function readUiPrefs(): UiPrefs {
  try {
    const raw = localStorage.getItem(UI_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as UiPrefs;
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
}

export function writeUiPrefs(prefs: UiPrefs): void {
  try {
    localStorage.setItem(UI_KEY, JSON.stringify(prefs));
  } catch {
    /* private mode / storage disabled — dev prefs are best-effort */
  }
}

export interface QueryOverrides {
  platform?: Skin;
  theme?: ThemeMode;
  transparency?: boolean;
  dev?: boolean;
}

/** ?platform=macos|windows|linux&theme=light|dark|system&transparency=on|off&dev=0|1 */
export function readQueryOverrides(): QueryOverrides {
  if (typeof window === 'undefined') return {};
  const q = new URLSearchParams(window.location.search);
  const out: QueryOverrides = {};
  const p = q.get('platform');
  if (p === 'macos' || p === 'windows' || p === 'linux') out.platform = p;
  const t = q.get('theme');
  if (t === 'light' || t === 'dark' || t === 'system') out.theme = t;
  const tr = q.get('transparency');
  if (tr === 'on' || tr === 'off') out.transparency = tr === 'on';
  const dev = q.get('dev');
  if (dev === '1' || dev === 'true') out.dev = true;
  if (dev === '0' || dev === 'false') out.dev = false;
  return out;
}

/** True when the Wails desktop host is present (generated bindings or runtime). */
export function hasWailsHost(): boolean {
  if (typeof window === 'undefined') return false;
  const w = window as unknown as {
    wails?: unknown;
    go?: { main?: { AppService?: { Call?: unknown } } };
  };
  return Boolean(w.go?.main?.AppService?.Call || w.wails);
}

/**
 * Platform/theme switcher is shown only for standalone browser runs and in
 * dev mode. `?dev=0` hides it even there; `?dev=1` forces it on.
 */
export function showDevTools(): boolean {
  const q = readQueryOverrides();
  if (q.dev !== undefined) return q.dev;
  return import.meta.env.DEV || !hasWailsHost();
}

/** Sync the shareable URL params when the reviewer flips platform/theme. */
export function syncQueryParams(platform: Skin, theme: ThemeMode | null, transparency?: boolean): void {
  if (typeof window === 'undefined') return;
  try {
    const url = new URL(window.location.href);
    url.searchParams.set('platform', platform);
    if (theme) url.searchParams.set('theme', theme);
    else url.searchParams.delete('theme');
    if (transparency !== undefined) url.searchParams.set('transparency', transparency ? 'on' : 'off');
    window.history.replaceState(window.history.state, '', url.toString());
  } catch {
    /* ignore */
  }
}

export function platformFromUserAgent(): Skin {
  if (typeof navigator === 'undefined') return 'macos';
  const ua = navigator.userAgent || '';
  if (/Mac/i.test(ua)) return 'macos';
  if (/Win/i.test(ua)) return 'windows';
  return 'linux';
}
