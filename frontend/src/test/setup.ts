import { beforeEach } from 'vitest';

// Minimal in-memory `localStorage` for the Node test environment.
//
// `src/mock/mockApi.ts` and `src/lib/platform.ts` read UI prefs from
// `localStorage` inside try/catch at construction/import time, so a missing
// global is survivable — but a deterministic stub keeps prefs tests honest
// and prevents cross-test leakage. `window`/`navigator` are intentionally
// not stubbed globally: Node provides `navigator`, and suites that need a
// `window.location` stub install one locally with `vi.stubGlobal`.
class MemoryStorage {
  private items = new Map<string, string>();

  get length(): number {
    return this.items.size;
  }

  clear(): void {
    this.items.clear();
  }

  getItem(key: string): string | null {
    return this.items.has(key) ? (this.items.get(key) as string) : null;
  }

  key(index: number): string | null {
    return Array.from(this.items.keys())[index] ?? null;
  }

  removeItem(key: string): void {
    this.items.delete(key);
  }

  setItem(key: string, value: string): void {
    this.items.set(String(key), String(value));
  }
}

const storage = new MemoryStorage();

Object.defineProperty(globalThis, 'localStorage', {
  value: storage,
  configurable: true,
  writable: true,
});

beforeEach(() => {
  storage.clear();
});
