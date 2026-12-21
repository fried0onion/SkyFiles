import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// `src/api.ts` (imported by the mock) pulls in the Wails adapter and the
// generated bindings. Unit tests never construct the real adapter, so it is
// stubbed out; the mock backend itself is exercised for real below.
vi.mock('../wails', () => ({
  createWailsApi: () => {
    throw new Error('Wails adapter is not available in unit tests');
  },
}));

import { ApiError, type Settings } from '../api';
import { MockSkyApi } from './mockApi';

/**
 * The mock backend simulates latency with `setTimeout` and animates running
 * transfers from elapsed wall-clock time (`Date.now()`). Fake timers drive
 * both deterministically: every mock call is started, timers are advanced
 * past its maximum simulated latency, and only then is the promise awaited.
 */
async function run<T>(promise: Promise<T>): Promise<T> {
  await vi.advanceTimersByTimeAsync(2_000);
  return promise;
}

/** Assert that a timer-gated mock call rejects with a given ApiError code. */
async function expectCode(promise: Promise<unknown>, code: string): Promise<void> {
  const assertion = expect(promise).rejects.toMatchObject({ code });
  await vi.advanceTimersByTimeAsync(2_000);
  await assertion;
}

let api: MockSkyApi;

beforeEach(() => {
  vi.useFakeTimers();
  vi.setSystemTime(new Date('2026-03-04T12:00:00Z'));
  // A fresh instance per test: seed state is rebuilt from scratch, so tests
  // never leak files, transfers or settings into each other.
  api = new MockSkyApi();
});

afterEach(() => {
  vi.useRealTimers();
});

describe('seeded accounts, providers and platform', () => {
  it('lists the seeded demo accounts with stable ids and aliases', async () => {
    const accounts = await api.listAccounts();
    expect(accounts.map((a) => a.id)).toEqual(
      expect.arrayContaining(['acc-gdrive', 'acc-dropbox', 'acc-onedrive', 'acc-s3', 'acc-local']),
    );
    expect(accounts).toHaveLength(5);
    expect(new Set(accounts.map((a) => a.alias)).size).toBe(5);
    // Seeded S3 config carries no secret material.
    const s3 = accounts.find((a) => a.id === 'acc-s3');
    expect(s3?.config.bucket).toBe('skyfiles-studio-archive');
    expect(s3?.config).not.toHaveProperty('secretAccessKey');
  });

  it('lists every provider spec including the demo cloud', async () => {
    const providers = await api.listProviders();
    expect(providers.map((p) => p.id)).toEqual(
      expect.arrayContaining(['gdrive', 'dropbox', 'onedrive', 's3', 'webdav', 'local', 'demo']),
    );
    expect(providers).toHaveLength(7);
  });

  it('reports a recognised platform skin in the Node test environment', async () => {
    const info = await api.getPlatformInfo();
    expect(['macos', 'windows', 'linux']).toContain(info.skin);
    expect(info.os.length).toBeGreaterThan(0);
  });

  it('lists account roots and nested folders', async () => {
    const root = await run(api.listDir({ accountId: 'acc-gdrive', path: '/' }));
    expect(root.folder).toBeNull();
    expect(root.entries.map((e) => e.name)).toEqual(
      expect.arrayContaining(['Documents', 'Photos', 'Invoices']),
    );

    const docs = await run(api.listDir({ accountId: 'acc-gdrive', path: '/Documents' }));
    expect(docs.folder?.name).toBe('Documents');
    expect(docs.folder?.isDir).toBe(true);
    expect(docs.entries.map((e) => e.name)).toContain('notes.md');
  });
});

describe('folder, rename and delete flows', () => {
  it('creates, renames (including subtree paths) and deletes folders and files', async () => {
    const folder = await run(
      api.createFolder({ accountId: 'acc-gdrive', parentPath: '/', name: 'Trip Ideas' }),
    );
    expect(folder.path).toBe('/Trip Ideas');
    expect(folder.isDir).toBe(true);

    const sub = await run(
      api.createFolder({ accountId: 'acc-gdrive', parentPath: '/Trip Ideas', name: 'Sub' }),
    );
    expect(sub.path).toBe('/Trip Ideas/Sub');

    const renamedFolder = await run(
      api.renameFile({ accountId: 'acc-gdrive', path: '/Trip Ideas', newName: 'Travel Ideas' }),
    );
    expect(renamedFolder.path).toBe('/Travel Ideas');
    const inside = await run(api.listDir({ accountId: 'acc-gdrive', path: '/Travel Ideas' }));
    expect(inside.entries.map((e) => e.path)).toContain('/Travel Ideas/Sub');

    const renamedFile = await run(
      api.renameFile({
        accountId: 'acc-gdrive',
        path: '/Documents/notes.md',
        newName: 'field-notes.md',
      }),
    );
    expect(renamedFile.path).toBe('/Documents/field-notes.md');
    expect(renamedFile.name).toBe('field-notes.md');

    await run(api.deleteFile({ accountId: 'acc-gdrive', path: '/Documents/field-notes.md' }));
    const docs = await run(api.listDir({ accountId: 'acc-gdrive', path: '/Documents' }));
    expect(docs.entries.map((e) => e.name)).not.toContain('field-notes.md');

    await run(api.deleteFile({ accountId: 'acc-gdrive', path: '/Travel Ideas' }));
    const root = await run(api.listDir({ accountId: 'acc-gdrive', path: '/' }));
    expect(root.entries.map((e) => e.name)).not.toContain('Travel Ideas');
  });

  it('rejects duplicate names, invalid names and missing items', async () => {
    await expectCode(
      api.createFolder({ accountId: 'acc-gdrive', parentPath: '/Documents', name: 'notes.md' }),
      'exists',
    );
    await expectCode(
      api.createFolder({ accountId: 'acc-gdrive', parentPath: '/', name: 'Bad/Name' }),
      'validation',
    );
    const missing = api.deleteFile({ accountId: 'acc-gdrive', path: '/Documents/nope.txt' });
    const missingAssertion = expect(missing).rejects.toBeInstanceOf(ApiError);
    await vi.advanceTimersByTimeAsync(2_000);
    await missingAssertion;
    await expectCode(
      api.listDir({ accountId: 'acc-nope', path: '/' }),
      'not-found',
    );
  });

  it('refuses to mutate locked files and folders containing locked files', async () => {
    await expectCode(
      api.createFolder({ accountId: 'acc-dropbox', parentPath: '/Design Assets', name: 'New' }),
      'locked',
    );
    await expectCode(
      api.renameFile({
        accountId: 'acc-dropbox',
        path: '/Design Assets/Brand Guidelines.pdf',
        newName: 'Brand Guidelines 2.pdf',
      }),
      'locked',
    );
    await expectCode(
      api.deleteFile({ accountId: 'acc-s3', path: '/Videos/product-demo.mp4' }),
      'locked',
    );
  });
});

describe('uploads (metadata only, no rawFile needed by the mock)', () => {
  it('creates files with inferred/explicit metadata and lists them', async () => {
    const created = await run(
      api.uploadFiles({
        accountId: 'acc-gdrive',
        parentPath: '/Documents',
        files: [
          { name: 'report.pdf', size: 2048, type: 'application/pdf' },
          { name: 'photo.png', size: 4096 },
        ],
      }),
    );
    expect(created.map((f) => f.name)).toEqual(['report.pdf', 'photo.png']);
    expect(created[0].path).toBe('/Documents/report.pdf');
    expect(created[0].size).toBe(2048);
    expect(created[0].mimeType).toBe('application/pdf');
    expect(created[1].kind).toBe('PNG image');

    const docs = await run(api.listDir({ accountId: 'acc-gdrive', path: '/Documents' }));
    expect(docs.entries.map((e) => e.name)).toContain('report.pdf');
    expect(docs.entries.map((e) => e.name)).toContain('photo.png');
  });

  it('de-duplicates colliding names and clamps negative sizes to zero', async () => {
    const first = await run(
      api.uploadFiles({
        accountId: 'acc-gdrive',
        parentPath: '/',
        files: [{ name: 'report.pdf', size: 10 }],
      }),
    );
    expect(first[0].name).toBe('report.pdf');
    const second = await run(
      api.uploadFiles({
        accountId: 'acc-gdrive',
        parentPath: '/',
        files: [
          { name: 'report.pdf', size: 10 },
          { name: 'empty.txt', size: -5 },
        ],
      }),
    );
    expect(second[0].name).toBe('report (2).pdf');
    expect(second[1].name).toBe('empty.txt');
    expect(second[1].size).toBe(0);
  });

  it('rejects an empty file selection', async () => {
    await expectCode(
      api.uploadFiles({ accountId: 'acc-gdrive', parentPath: '/', files: [] }),
      'validation',
    );
  });

  it('records a completed, verified upload transfer for each file', async () => {
    await run(
      api.uploadFiles({
        accountId: 'acc-gdrive',
        parentPath: '/Documents',
        files: [{ name: 'report.pdf', size: 2048 }],
      }),
    );
    const transfers = await run(api.listTransfers());
    const upload = transfers.find((t) => t.name === 'report.pdf' && t.kind === 'upload');
    expect(upload).toBeDefined();
    expect(upload?.status).toBe('completed');
    expect(upload?.verified).toBe(true);
    expect(upload?.sha256).toMatch(/^[0-9a-f]{64}$/);
    expect(upload?.transferredBytes).toBe(2048);
  });
});

describe('pin and favorite flags', () => {
  it('toggles favorite and reflects it in the favorites listing', async () => {
    const before = await api.listFavorites();
    expect(before.map((f) => f.path)).not.toContain('/Documents/budget-2026.xlsx');

    const fav = await run(
      api.setFavorite({ accountId: 'acc-gdrive', path: '/Documents/budget-2026.xlsx', favorite: true }),
    );
    expect(fav.favorite).toBe(true);
    const during = await api.listFavorites();
    expect(during.map((f) => f.path)).toContain('/Documents/budget-2026.xlsx');

    const unfav = await run(
      api.setFavorite({ accountId: 'acc-gdrive', path: '/Documents/budget-2026.xlsx', favorite: false }),
    );
    expect(unfav.favorite).toBe(false);
    const after = await api.listFavorites();
    expect(after.map((f) => f.path)).not.toContain('/Documents/budget-2026.xlsx');
  });

  it('pins and unpins files, adjusting cache stats exactly once per change', async () => {
    const statsBefore = await api.getCacheStats();
    const pinnedBytesBefore = statsBefore.pinnedBytes;
    const pinnedCountBefore = statsBefore.pinnedCount;

    const pinned = await run(
      api.setPinned({ accountId: 'acc-gdrive', path: '/Documents/budget-2026.xlsx', pinned: true }),
    );
    expect(pinned.pinned).toBe(true);
    const statsPinned = await api.getCacheStats();
    expect(statsPinned.pinnedCount).toBe(pinnedCountBefore + 1);
    expect(statsPinned.pinnedBytes).toBe(pinnedBytesBefore + pinned.size);

    const unpinned = await run(
      api.setPinned({ accountId: 'acc-gdrive', path: '/Documents/budget-2026.xlsx', pinned: false }),
    );
    expect(unpinned.pinned).toBe(false);
    const statsAfter = await api.getCacheStats();
    expect(statsAfter.pinnedCount).toBe(pinnedCountBefore);
    expect(statsAfter.pinnedBytes).toBe(pinnedBytesBefore);
  });

  it('rejects pinning folders and files over the single-file offline limit', async () => {
    await expectCode(
      api.setPinned({ accountId: 'acc-gdrive', path: '/Documents', pinned: true }),
      'validation',
    );
    await expectCode(
      api.setPinned({ accountId: 'acc-s3', path: '/Archive/2025-raw-footage.zip', pinned: true }),
      'too-large',
    );
  });
});

describe('transfers list, summary and history clearing', () => {
  it('seeds active and history transfers with a consistent summary', async () => {
    const summary = await run(api.getTransferSummary());
    expect(summary.activeCount).toBe(3);
    expect(summary.activeUploads).toBe(2);
    expect(summary.activeDownloads).toBe(1);
    expect(summary.historyCount).toBe(4);
    expect(summary.completedCount).toBe(2);
    expect(summary.failedCount).toBe(1);
    expect(summary.pendingBytes).toBeGreaterThan(0);
    expect(summary.uploadBytesPerSecond).toBeGreaterThanOrEqual(0);
    expect(summary.downloadBytesPerSecond).toBeGreaterThanOrEqual(0);
    expect(summary.totalBytesPerSecond).toBe(
      summary.uploadBytesPerSecond + summary.downloadBytesPerSecond,
    );

    const transfers = await run(api.listTransfers());
    expect(transfers).toHaveLength(7);
    expect(transfers.map((t) => t.status)).toContain('running');
    expect(transfers.map((t) => t.status)).toContain('completed');
    expect(transfers.map((t) => t.status)).toContain('failed');
    expect(transfers.map((t) => t.status)).toContain('canceled');
    for (const t of transfers) {
      expect(t.transferredBytes).toBeGreaterThanOrEqual(0);
      expect(t.transferredBytes).toBeLessThanOrEqual(t.totalBytes);
      expect(t.bytesPerSecond).toBeGreaterThanOrEqual(0);
    }
  });

  it('advances running transfers with elapsed fake time without finishing them', async () => {
    const first = await run(api.listTransfers());
    const before = first.find((t) => t.id === 'tr-upload-product-demo');
    expect(before?.status).toBe('running');

    await vi.advanceTimersByTimeAsync(3_000);
    const second = await run(api.listTransfers());
    const after = second.find((t) => t.id === 'tr-upload-product-demo');
    expect(after).toBeDefined();
    expect(after?.transferredBytes).toBeGreaterThan(before?.transferredBytes ?? 0);
    expect(after?.status).toBe('running');

    const limited = await run(api.listTransfers(2));
    expect(limited).toHaveLength(2);
  });

  it('clearTransferHistory removes only finished transfers', async () => {
    await run(api.clearTransferHistory());
    const afterFirstClear = await run(api.listTransfers());
    expect(afterFirstClear).toHaveLength(3);
    expect(afterFirstClear.every((t) => t.status === 'running' || t.status === 'paused')).toBe(true);

    const summary = await run(api.getTransferSummary());
    expect(summary.historyCount).toBe(0);
    expect(summary.activeCount).toBe(3);

    await run(
      api.uploadFiles({
        accountId: 'acc-gdrive',
        parentPath: '/',
        files: [{ name: 'later.txt', size: 128 }],
      }),
    );
    const afterUpload = await run(api.getTransferSummary());
    expect(afterUpload.historyCount).toBe(1);
    expect(afterUpload.completedCount).toBe(1);
    expect(afterUpload.activeCount).toBe(3);

    await run(api.clearTransferHistory());
    const final = await run(api.listTransfers());
    expect(final).toHaveLength(3);
    expect(final.map((t) => t.name)).not.toContain('later.txt');
  });
});

describe('settings clamping and persistence', () => {
  it('clamps numeric limits into their allowed ranges', async () => {
    const saved = await api.updateSettings({
      cacheLimitGB: 9999,
      thumbnailLimitMB: 1,
      hotRetentionDays: 0,
      minFreeSpaceGB: -5,
    });
    expect(saved.cacheLimitGB).toBe(500);
    expect(saved.thumbnailLimitMB).toBe(32);
    expect(saved.hotRetentionDays).toBe(1);
    expect(saved.minFreeSpaceGB).toBe(0);
  });

  it('falls back to defaults for non-finite numbers and empty mount base', async () => {
    const saved = await api.updateSettings({
      cacheLimitGB: Number.NaN,
      mountBasePath: '   ',
    });
    expect(saved.cacheLimitGB).toBe(10);
    expect(saved.mountBasePath).toBe('~/SkyFiles');
  });

  it('normalises invalid theme and video engine values', async () => {
    const saved = await api.updateSettings({
      theme: 'neon' as Settings['theme'],
      videoPlayerEngine: 'hls' as Settings['videoPlayerEngine'],
    });
    expect(saved.theme).toBe('system');
    expect(saved.videoPlayerEngine).toBe('auto');
  });

  it('persists valid values across getSettings and cache stats', async () => {
    const saved = await api.updateSettings({
      theme: 'dark',
      videoPlayerEngine: 'mpv',
      cacheLimitGB: 42,
      thumbnailsEnabled: false,
    });
    expect(saved.theme).toBe('dark');
    expect(saved.videoPlayerEngine).toBe('mpv');
    expect(saved.thumbnailsEnabled).toBe(false);

    const fetched = await api.getSettings();
    expect(fetched).toEqual(saved);

    const stats = await api.getCacheStats();
    expect(stats.cacheLimitBytes).toBe(42 * 1024 ** 3);
    // Turning thumbnails off clears the thumbnail cache in the mock.
    expect(stats.thumbnailBytes).toBe(0);
    expect(stats.thumbnailCount).toBe(0);
  });
});

describe('mount suggestions and lifecycle', () => {
  it('suggests a FUSE path for auto/fuse modes', async () => {
    const all = await api.suggestMountLocation({ scope: 'all', mode: 'auto' });
    expect(all.resolvedMode).toBe('fuse');
    expect(all.kind).toBe('path');
    expect(all.location).toBe('~/SkyFiles/All Clouds');

    const one = await api.suggestMountLocation({ scope: 'acc-gdrive', mode: 'fuse' });
    expect(one.resolvedMode).toBe('fuse');
    expect(one.kind).toBe('path');
    expect(one.location).toBe('~/SkyFiles/Google Drive');
  });

  it('suggests a WebDAV URL for webdav mode, slugified per scope', async () => {
    const one = await api.suggestMountLocation({ scope: 'acc-gdrive', mode: 'webdav' });
    expect(one.resolvedMode).toBe('webdav');
    expect(one.kind).toBe('url');
    expect(one.location).toBe('http://127.0.0.1:7420/dav/google-drive/');
    expect(one.hint).toContain('skyfiles');

    const all = await api.suggestMountLocation({ scope: 'all', mode: 'webdav' });
    expect(all.location).toBe('http://127.0.0.1:7420/dav/all-clouds/');
  });

  it('rejects suggestions for unknown accounts', async () => {
    await expectCode(
      api.suggestMountLocation({ scope: 'acc-nope', mode: 'fuse' }),
      'not-found',
    );
  });

  it('creates, de-duplicates and removes mounts', async () => {
    const mountsBefore = await api.listMounts();
    expect(mountsBefore.map((m) => m.scope)).toContain('acc-s3');

    // Every cloud is mounted by default in the seeds; free these two scopes first.
    for (const scope of ['acc-gdrive', 'acc-local']) {
      const seeded = mountsBefore.find((m) => m.scope === scope);
      if (seeded) await run(api.unmountMount({ id: seeded.id }));
    }

    const webdav = await run(api.createMount({ scope: 'acc-gdrive', mode: 'webdav' }));
    expect(webdav.mode).toBe('webdav');
    expect(webdav.location).toBe('http://127.0.0.1:7420/dav/google-drive/');
    expect(webdav.username).toBe('skyfiles');
    expect(webdav.token).toMatch(/^sf_dav_/);
    expect(webdav.configId).toBeTruthy();

    const fuse = await run(api.createMount({ scope: 'acc-local', mode: 'fuse' }));
    expect(fuse.mode).toBe('fuse');
    expect(fuse.location).toBe('~/SkyFiles/MacBook Pro');
    expect(fuse.token).toBeUndefined();

    expect(await api.listMounts()).toHaveLength(mountsBefore.length);

    await expectCode(api.createMount({ scope: 'acc-gdrive', mode: 'fuse' }), 'exists');
    // Deleting the saved configuration is refused while it is mounted.
    await expectCode(api.deleteMountConfig({ id: webdav.configId! }), 'conflict');

    await run(api.unmountMount({ id: webdav.id }));
    const remaining = await api.listMounts();
    expect(remaining.map((m) => m.id)).not.toContain(webdav.id);
    await expectCode(api.unmountMount({ id: webdav.id }), 'not-found');

    // Unmount keeps the configuration; it can be started again and only
    // then deleted once unmounted.
    const configs = await api.listMountConfigs();
    expect(configs.map((c) => c.id)).toContain(webdav.configId);
    const restarted = await run(api.startMountConfig({ id: webdav.configId! }));
    expect(restarted.configId).toBe(webdav.configId);
    await run(api.unmountMount({ id: restarted.id }));
    await run(api.deleteMountConfig({ id: webdav.configId! }));
    expect((await api.listMountConfigs()).map((c) => c.id)).not.toContain(webdav.configId);
    await expectCode(api.startMountConfig({ id: webdav.configId! }), 'not-found');
  });
});

describe('adding accounts', () => {
  it('seeds a demo account workspace and drops secret fields from config', async () => {
    const demo = await run(
      api.addAccount({ provider: 'demo', name: 'Playground Demo', fields: {} }),
    );
    expect(demo.provider).toBe('demo');
    expect(demo.id).toMatch(/^acc-demo-/);
    const demoRoot = await run(api.listDir({ accountId: demo.id, path: '/' }));
    expect(demoRoot.entries.map((e) => e.name)).toContain('Documents');
    expect(demoRoot.entries.map((e) => e.name)).toContain('Projects');

    const s3 = await run(
      api.addAccount({
        provider: 's3',
        name: 'Archive Two',
        fields: {
          endpoint: 'https://s3.example.com',
          region: 'eu-central-1',
          bucket: 'second-bucket',
          accessKeyId: 'AKIDEXAMPLE',
          secretAccessKey: 'do-not-store-me',
        },
      }),
    );
    expect(s3.config.bucket).toBe('second-bucket');
    expect(s3.config.accessKeyId).toBe('AKIDEXAMPLE');
    expect(s3.config).not.toHaveProperty('secretAccessKey');
    const accounts = await api.listAccounts();
    const stored = accounts.find((a) => a.id === s3.id);
    expect(stored?.config).not.toHaveProperty('secretAccessKey');
  });

  it('rejects duplicate account names and unknown providers', async () => {
    await expectCode(
      api.addAccount({ provider: 'gdrive', name: 'Google Drive', fields: {} }),
      'exists',
    );
    await expectCode(
      api.addAccount({ provider: 'nope', name: 'Mystery', fields: {} }),
      'not-found',
    );
  });
});

describe('search and recent activity', () => {
  it('searches by name, honours account scope and returns [] for empty queries', async () => {
    const hits = await run(api.searchFiles({ query: 'notes' }));
    expect(hits.map((f) => f.name)).toContain('notes.md');

    const scoped = await run(api.searchFiles({ query: 'notes', accountId: 'acc-s3' }));
    expect(scoped).toEqual([]);

    const empty = await run(api.searchFiles({ query: '  ' }));
    expect(empty).toEqual([]);
  });

  it('records recent entries and clears them', async () => {
    const initial = await api.listRecent();
    expect(initial.length).toBeGreaterThan(0);

    await api.recordRecent({ accountId: 'acc-gdrive', path: '/Documents/notes.md', action: 'opened' });
    const afterRecord = await api.listRecent();
    expect(afterRecord[0].entry.action).toBe('opened');
    expect(afterRecord[0].entry.name).toBe('notes.md');
    expect(afterRecord[0].entry.path).toBe('/Google Drive/Documents/notes.md');
    expect(afterRecord[0].file?.name).toBe('notes.md');

    await run(api.clearRecent());
    expect(await api.listRecent()).toEqual([]);
  });
});
