import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  SKIN_DESCRIPTION,
  SKIN_LABEL,
  hasWailsHost,
  platformFromUserAgent,
  readQueryOverrides,
  readUiPrefs,
  showDevTools,
  syncQueryParams,
  writeUiPrefs,
} from './platform';

const UI_KEY = 'skyfiles.ui.v1';

/** Install a minimal `window` global with the given search string. */
function stubWindow(search: string, extra: Record<string, unknown> = {}): void {
  vi.stubGlobal('window', {
    location: { search, href: `http://127.0.0.1:9245/${search}` },
    history: { state: null, replaceState: vi.fn() },
    ...extra,
  });
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe('UI prefs storage', () => {
  it('round-trips prefs through localStorage', () => {
    writeUiPrefs({ platform: 'windows', theme: 'dark', transparency: false });
    expect(readUiPrefs()).toEqual({ platform: 'windows', theme: 'dark', transparency: false });
    expect(JSON.parse(localStorage.getItem(UI_KEY) ?? '{}')).toEqual({
      platform: 'windows',
      theme: 'dark',
      transparency: false,
    });
  });

  it('returns {} when nothing is stored yet', () => {
    expect(readUiPrefs()).toEqual({});
  });

  it('returns {} for corrupt or non-object stored values', () => {
    localStorage.setItem(UI_KEY, 'not-json{');
    expect(readUiPrefs()).toEqual({});
    localStorage.setItem(UI_KEY, '42');
    expect(readUiPrefs()).toEqual({});
    localStorage.setItem(UI_KEY, 'null');
    expect(readUiPrefs()).toEqual({});
  });

  it('swallows storage write failures (private mode)', () => {
    vi.stubGlobal('localStorage', {
      getItem: () => null,
      setItem: () => {
        throw new Error('QuotaExceededError');
      },
    });
    expect(() => writeUiPrefs({ theme: 'light' })).not.toThrow();
  });
});

describe('readQueryOverrides', () => {
  it('parses valid platform, theme, transparency and dev overrides', () => {
    stubWindow('?platform=macos&theme=dark&transparency=off&dev=0');
    expect(readQueryOverrides()).toEqual({
      platform: 'macos',
      theme: 'dark',
      transparency: false,
      dev: false,
    });
  });

  it('accepts dev=true/false spellings', () => {
    stubWindow('?dev=true');
    expect(readQueryOverrides()).toEqual({ dev: true });
    stubWindow('?dev=false&transparency=on&theme=system&platform=linux');
    expect(readQueryOverrides()).toEqual({
      platform: 'linux',
      theme: 'system',
      transparency: true,
      dev: false,
    });
  });

  it('ignores unrecognised values', () => {
    stubWindow('?platform=ios&theme=neon&transparency=maybe&dev=yes');
    expect(readQueryOverrides()).toEqual({});
  });

  it('returns {} when there is no window', () => {
    vi.stubGlobal('window', undefined);
    expect(readQueryOverrides()).toEqual({});
  });
});

describe('hasWailsHost', () => {
  it('is false for a plain browser window', () => {
    stubWindow('');
    expect(hasWailsHost()).toBe(false);
  });

  it('is true when the Wails runtime or AppService binding is present', () => {
    stubWindow('', { wails: {} });
    expect(hasWailsHost()).toBe(true);
    stubWindow('', { go: { main: { AppService: { Call: () => '{}' } } } });
    expect(hasWailsHost()).toBe(true);
  });

  it('is false without a window', () => {
    vi.stubGlobal('window', undefined);
    expect(hasWailsHost()).toBe(false);
  });
});

describe('showDevTools', () => {
  it('lets the ?dev= override win in both directions', () => {
    stubWindow('?dev=0');
    expect(showDevTools()).toBe(false);
    stubWindow('?dev=1');
    expect(showDevTools()).toBe(true);
  });
});

describe('syncQueryParams', () => {
  it('writes platform/transparency into the URL and drops a null theme', () => {
    const replaceState = vi.fn();
    vi.stubGlobal('window', {
      location: { href: 'http://127.0.0.1:9245/?theme=dark&other=1' },
      history: { state: { step: 1 }, replaceState },
    });
    syncQueryParams('windows', null, false);
    expect(replaceState).toHaveBeenCalledTimes(1);
    const calledUrl = replaceState.mock.calls[0][2] as string;
    const url = new URL(calledUrl);
    expect(url.searchParams.get('platform')).toBe('windows');
    expect(url.searchParams.get('theme')).toBeNull();
    expect(url.searchParams.get('transparency')).toBe('off');
    expect(url.searchParams.get('other')).toBe('1');
  });

  it('sets the theme when one is given', () => {
    const replaceState = vi.fn();
    vi.stubGlobal('window', {
      location: { href: 'http://127.0.0.1:9245/' },
      history: { state: null, replaceState },
    });
    syncQueryParams('macos', 'light');
    const url = new URL(replaceState.mock.calls[0][2] as string);
    expect(url.searchParams.get('platform')).toBe('macos');
    expect(url.searchParams.get('theme')).toBe('light');
    expect(url.searchParams.get('transparency')).toBeNull();
  });

  it('does nothing without a window', () => {
    vi.stubGlobal('window', undefined);
    expect(() => syncQueryParams('linux', 'dark', true)).not.toThrow();
  });
});

describe('platformFromUserAgent', () => {
  it('maps macOS and Windows user agents to their skins', () => {
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X)' });
    expect(platformFromUserAgent()).toBe('macos');
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0 (Windows NT 10.0; Win64)' });
    expect(platformFromUserAgent()).toBe('windows');
  });

  it('falls back to linux for other and empty user agents', () => {
    vi.stubGlobal('navigator', { userAgent: 'Mozilla/5.0 (X11; Linux x86_64)' });
    expect(platformFromUserAgent()).toBe('linux');
    vi.stubGlobal('navigator', { userAgent: '' });
    expect(platformFromUserAgent()).toBe('linux');
  });
});

describe('skin labels', () => {
  it('labels every skin', () => {
    expect(SKIN_LABEL).toEqual({ macos: 'macOS', windows: 'Windows', linux: 'Linux' });
    expect(SKIN_DESCRIPTION.macos).toContain('Liquid Glass');
    expect(SKIN_DESCRIPTION.windows).toContain('Fluent');
    expect(SKIN_DESCRIPTION.linux).toContain('sky-aurora');
  });
});
