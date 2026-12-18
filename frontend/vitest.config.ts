import { defineConfig } from 'vitest/config';

// Headless unit tests for pure frontend helpers and the in-memory mock
// backend. No jsdom/browser environment is needed: the suites run in Node
// and stub only the `localStorage` surface the code under test touches
// (see src/test/setup.ts). Test files live next to the code they cover and
// are never imported by the app entry, so they are not bundled by Vite.
export default defineConfig({
  test: {
    environment: 'node',
    include: ['src/**/*.test.ts', 'src/**/*.test.tsx'],
    setupFiles: ['./src/test/setup.ts'],
  },
});
