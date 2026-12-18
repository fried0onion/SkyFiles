import { describe, expect, it, vi } from 'vitest';

// `src/api.ts` imports the Wails adapter, which in turn imports the generated
// Wails bindings and `@wailsio/runtime`. The pure path helpers under test do
// not need a desktop host, so the adapter module is replaced with a stub that
// fails loudly if anything tries to construct it.
vi.mock('./wails', () => ({
  createWailsApi: () => {
    throw new Error('Wails adapter is not available in unit tests');
  },
}));

import {
  ApiError,
  api,
  baseName,
  fileKey,
  joinPath,
  parentPath,
  unifiedPath,
} from './api';

describe('fileKey', () => {
  it('joins account id and path for root and nested files', () => {
    expect(fileKey({ accountId: 'acc-gdrive', path: '/' })).toBe('acc-gdrive:/');
    expect(fileKey({ accountId: 'acc-gdrive', path: '/Documents/notes.md' })).toBe(
      'acc-gdrive:/Documents/notes.md',
    );
  });

  it('distinguishes identical paths in different accounts', () => {
    const a = fileKey({ accountId: 'acc-a', path: '/Documents/notes.md' });
    const b = fileKey({ accountId: 'acc-b', path: '/Documents/notes.md' });
    expect(a).not.toBe(b);
  });
});

describe('unifiedPath', () => {
  it('renders the account alias alone for root paths', () => {
    expect(unifiedPath({ accountName: 'Google Drive', path: '/' })).toBe('/Google Drive');
    expect(unifiedPath({ accountName: 'Google Drive', path: '' })).toBe('/Google Drive');
  });

  it('prefixes nested paths with the alias', () => {
    expect(unifiedPath({ accountName: 'Google Drive', path: '/Photos/hero.png' })).toBe(
      '/Google Drive/Photos/hero.png',
    );
    expect(unifiedPath({ accountName: 'Google Drive', path: 'Photos/hero.png' })).toBe(
      '/Google Drive/Photos/hero.png',
    );
  });

  it('strips stray slashes around the alias', () => {
    expect(unifiedPath({ accountName: '/Google Drive/', path: '/Photos' })).toBe(
      '/Google Drive/Photos',
    );
  });
});

describe('parentPath', () => {
  it('returns / for the root, empty input and top-level entries', () => {
    expect(parentPath('/')).toBe('/');
    expect(parentPath('')).toBe('/');
    expect(parentPath('/Documents')).toBe('/');
    expect(parentPath('notes.md')).toBe('/');
  });

  it('returns the containing directory for nested paths', () => {
    expect(parentPath('/Documents/notes.md')).toBe('/Documents');
    expect(parentPath('/a/b/c.txt')).toBe('/a/b');
  });
});

describe('baseName', () => {
  it('returns an empty string for root and empty input', () => {
    expect(baseName('/')).toBe('');
    expect(baseName('')).toBe('');
  });

  it('returns the final segment for nested and bare names', () => {
    expect(baseName('/Documents/notes.md')).toBe('notes.md');
    expect(baseName('/Documents')).toBe('Documents');
    expect(baseName('notes.md')).toBe('notes.md');
  });
});

describe('joinPath', () => {
  it('joins onto the root and empty parents with a single slash', () => {
    expect(joinPath('/', 'New Folder')).toBe('/New Folder');
    expect(joinPath('', 'New Folder')).toBe('/New Folder');
  });

  it('joins nested parents and strips trailing slashes', () => {
    expect(joinPath('/Documents', 'notes.md')).toBe('/Documents/notes.md');
    expect(joinPath('/Documents/', 'notes.md')).toBe('/Documents/notes.md');
    expect(joinPath('/a/b', 'c')).toBe('/a/b/c');
  });
});

describe('ApiError', () => {
  it('is an Error carrying its stable code, name and message', () => {
    const err = new ApiError('locked', 'Open elsewhere');
    expect(err).toBeInstanceOf(Error);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.name).toBe('ApiError');
    expect(err.code).toBe('locked');
    expect(err.message).toBe('Open elsewhere');
  });
});

describe('selectApi fallback', () => {
  it('uses the mock backend when no window/Wails host is present', () => {
    // The Node test environment has no `window`, so `selectApi()` at module
    // load falls back to the in-memory mock adapter.
    expect(api.kind).toBe('mock');
  });
});
