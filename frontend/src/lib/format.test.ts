import { describe, expect, it } from 'vitest';
import {
  dayGroup,
  elapsedSince,
  formatBytes,
  formatClock,
  formatDateTime,
  formatEta,
  formatGBFromBytes,
  formatSpeed,
  formatStorage,
  hashString,
  modKey,
  parseClock,
  pluralize,
  relativeTime,
  titleCase,
} from './format';

const KB = 1024;
const MB = 1024 * KB;
const GB = 1024 * MB;
const TB = 1024 * GB;
const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

// Fixed local wall-clock anchor (Mar 4, 2026, 14:32) so the relative-date
// helpers are tested against calendar buckets, not the real clock.
const NOW = new Date(2026, 2, 4, 14, 32).getTime();
const iso = (ms: number): string => new Date(ms).toISOString();
const at = (year: number, month: number, day: number, hour = 9, minute = 15): string =>
  iso(new Date(year, month, day, hour, minute).getTime());

describe('formatBytes', () => {
  it('renders zero, negative and non-finite inputs as 0 B', () => {
    expect(formatBytes(0)).toBe('0 B');
    expect(formatBytes(-512)).toBe('0 B');
    expect(formatBytes(Number.NaN)).toBe('0 B');
    expect(formatBytes(Number.POSITIVE_INFINITY)).toBe('0 B');
  });

  it('renders whole bytes below 1 KiB', () => {
    expect(formatBytes(1)).toBe('1 B');
    expect(formatBytes(512)).toBe('512 B');
    expect(formatBytes(1023)).toBe('1023 B');
  });

  it('scales through KB, MB, GB and TB and trims trailing .0', () => {
    expect(formatBytes(KB)).toBe('1 KB');
    expect(formatBytes(1536)).toBe('1.5 KB');
    expect(formatBytes(248 * MB)).toBe('248 MB');
    expect(formatBytes(1.5 * MB)).toBe('1.5 MB');
    expect(formatBytes(2 * GB)).toBe('2 GB');
    expect(formatBytes(2.5 * GB)).toBe('2.5 GB');
    expect(formatBytes(3 * TB)).toBe('3 TB');
  });

  it('caps scaling at TB for very large values', () => {
    expect(formatBytes(2048 * TB)).toBe('2048 TB');
  });

  it('uses two fraction digits in precise mode for values under 20', () => {
    expect(formatBytes(1536, { precise: true })).toBe('1.50 KB');
    expect(formatBytes(15.5 * KB, { precise: true })).toBe('15.50 KB');
    // ".00" is still trimmed in precise mode.
    expect(formatBytes(KB, { precise: true })).toBe('1 KB');
    // Without `precise`, one digit is used instead.
    expect(formatBytes(1536)).toBe('1.5 KB');
  });

  it('is re-exported as formatStorage for meter numbers', () => {
    expect(formatStorage(5.4 * GB)).toBe(formatBytes(5.4 * GB));
    expect(formatStorage(0)).toBe('0 B');
  });
});

describe('formatGBFromBytes', () => {
  it('uses two decimals below 10 GB and one at or above it', () => {
    expect(formatGBFromBytes(0)).toBe('0.00 GB');
    expect(formatGBFromBytes(5 * GB)).toBe('5.00 GB');
    expect(formatGBFromBytes(12.5 * GB)).toBe('12.5 GB');
  });
});

describe('formatSpeed', () => {
  it('renders sub-byte-per-second and invalid rates as 0 B/s', () => {
    expect(formatSpeed(0)).toBe('0 B/s');
    expect(formatSpeed(0.5)).toBe('0 B/s');
    expect(formatSpeed(-1024)).toBe('0 B/s');
    expect(formatSpeed(Number.NaN)).toBe('0 B/s');
    expect(formatSpeed(Number.POSITIVE_INFINITY)).toBe('0 B/s');
  });

  it('appends /s to the formatted byte rate', () => {
    expect(formatSpeed(512)).toBe('512 B/s');
    expect(formatSpeed(1.5 * MB)).toBe('1.5 MB/s');
    expect(formatSpeed(GB)).toBe('1 GB/s');
  });
});

describe('formatEta', () => {
  it('renders non-positive and invalid values as an em dash', () => {
    expect(formatEta(0)).toBe('\u2014');
    expect(formatEta(-30)).toBe('\u2014');
    expect(formatEta(Number.NaN)).toBe('\u2014');
    expect(formatEta(Number.POSITIVE_INFINITY)).toBe('\u2014');
  });

  it('ceilings sub-minute values to whole seconds', () => {
    expect(formatEta(8)).toBe('8s');
    expect(formatEta(8.2)).toBe('9s');
    expect(formatEta(59)).toBe('59s');
  });

  it('formats minutes with zero-padded leftover seconds', () => {
    expect(formatEta(60)).toBe('1m');
    expect(formatEta(120)).toBe('2m');
    expect(formatEta(134)).toBe('2m 14s');
    expect(formatEta(605)).toBe('10m 05s');
  });

  it('formats hours with zero-padded leftover minutes', () => {
    expect(formatEta(3600)).toBe('1h 00m');
    expect(formatEta(3661)).toBe('1h 01m');
    expect(formatEta(7325)).toBe('2h 02m');
  });
});

describe('formatClock / parseClock', () => {
  it('renders invalid and negative input as 0:00', () => {
    expect(formatClock(0)).toBe('0:00');
    expect(formatClock(-5)).toBe('0:00');
    expect(formatClock(Number.NaN)).toBe('0:00');
    expect(formatClock(Number.POSITIVE_INFINITY)).toBe('0:00');
  });

  it('formats m:ss and h:mm:ss clocks, flooring fractional seconds', () => {
    expect(formatClock(9)).toBe('0:09');
    expect(formatClock(59.9)).toBe('0:59');
    expect(formatClock(60)).toBe('1:00');
    expect(formatClock(134)).toBe('2:14');
    expect(formatClock(3600)).toBe('1:00:00');
    expect(formatClock(3729)).toBe('1:02:09');
  });

  it('parses m:ss, h:mm:ss, bare seconds and padded input', () => {
    expect(parseClock(undefined)).toBe(0);
    expect(parseClock('')).toBe(0);
    expect(parseClock('0:32')).toBe(32);
    expect(parseClock('2:14')).toBe(134);
    expect(parseClock('1:02:09')).toBe(3729);
    expect(parseClock('90')).toBe(90);
    expect(parseClock(' 2 : 14 ')).toBe(134);
  });

  it('returns 0 for malformed or negative clock parts', () => {
    expect(parseClock('abc')).toBe(0);
    expect(parseClock('2:-5')).toBe(0);
    expect(parseClock('-1:00')).toBe(0);
    expect(parseClock('1:NaN')).toBe(0);
  });

  it('round-trips through formatClock', () => {
    for (const seconds of [0, 9, 60, 605, 3729, 7325]) {
      expect(parseClock(formatClock(seconds))).toBe(seconds);
    }
  });
});

describe('relativeTime', () => {
  it('renders missing and unparsable input as an em dash', () => {
    expect(relativeTime(undefined, NOW)).toBe('\u2014');
    expect(relativeTime('', NOW)).toBe('\u2014');
    expect(relativeTime('not-a-date', NOW)).toBe('\u2014');
  });

  it('renders the last minute and future timestamps as just now', () => {
    expect(relativeTime(iso(NOW - 30_000), NOW)).toBe('just now');
    expect(relativeTime(iso(NOW - 59_000), NOW)).toBe('just now');
    expect(relativeTime(iso(NOW + HOUR), NOW)).toBe('just now');
  });

  it('renders minute and hour buckets', () => {
    expect(relativeTime(iso(NOW - MIN), NOW)).toBe('1 min ago');
    expect(relativeTime(iso(NOW - 12 * MIN), NOW)).toBe('12 min ago');
    expect(relativeTime(iso(NOW - 3 * HOUR), NOW)).toBe('3 hr ago');
  });

  it('renders yesterday and day counts within the last week', () => {
    expect(relativeTime(iso(NOW - DAY), NOW)).toBe('Yesterday');
    expect(relativeTime(iso(NOW - 4 * DAY), NOW)).toBe('4 days ago');
  });

  it('falls back to a short date, with the year when it differs', () => {
    expect(relativeTime(at(2026, 0, 10), NOW)).toBe('Jan 10');
    expect(relativeTime(at(2025, 11, 25), NOW)).toBe('Dec 25, 2025');
  });
});

describe('formatDateTime', () => {
  it('renders missing and unparsable input as an em dash', () => {
    expect(formatDateTime(undefined, NOW)).toBe('\u2014');
    expect(formatDateTime('not-a-date', NOW)).toBe('\u2014');
  });

  it('prefixes today and yesterday with the local clock time', () => {
    expect(formatDateTime(at(2026, 2, 4), NOW)).toBe('Today, 09:15');
    expect(formatDateTime(at(2026, 2, 3), NOW)).toBe('Yesterday, 09:15');
  });

  it('falls back to the short date plus time for older dates', () => {
    expect(formatDateTime(at(2026, 0, 10), NOW)).toBe('Jan 10, 09:15');
    expect(formatDateTime(at(2025, 11, 25), NOW)).toBe('Dec 25, 2025, 09:15');
  });
});

describe('elapsedSince', () => {
  it('renders missing input as an em dash and recent input as just now', () => {
    expect(elapsedSince(undefined, NOW)).toBe('\u2014');
    expect(elapsedSince(iso(NOW - 30_000), NOW)).toBe('just now');
    expect(elapsedSince(iso(NOW + HOUR), NOW)).toBe('just now');
  });

  it('renders minutes, hours with optional minutes, and days', () => {
    expect(elapsedSince(iso(NOW - 41 * MIN), NOW)).toBe('41 min');
    expect(elapsedSince(iso(NOW - (2 * HOUR + 14 * MIN)), NOW)).toBe('2 hr 14 min');
    expect(elapsedSince(iso(NOW - 2 * HOUR), NOW)).toBe('2 hr');
    expect(elapsedSince(iso(NOW - DAY), NOW)).toBe('1 day');
    expect(elapsedSince(iso(NOW - 3 * DAY), NOW)).toBe('3 days');
  });
});

describe('dayGroup', () => {
  it('buckets today, yesterday, this week and earlier', () => {
    expect(dayGroup(iso(NOW), NOW)).toBe('Today');
    expect(dayGroup(iso(NOW - DAY), NOW)).toBe('Yesterday');
    expect(dayGroup(iso(NOW - 3 * DAY), NOW)).toBe('Earlier this week');
    expect(dayGroup(iso(NOW - 7 * DAY), NOW)).toBe('Earlier');
    expect(dayGroup(iso(NOW - 30 * DAY), NOW)).toBe('Earlier');
  });

  it('treats future dates as today', () => {
    expect(dayGroup(iso(NOW + DAY), NOW)).toBe('Today');
  });
});

describe('small helpers', () => {
  it('pluralize picks singular only for exactly 1', () => {
    expect(pluralize(1, 'item')).toBe('1 item');
    expect(pluralize(0, 'item')).toBe('0 items');
    expect(pluralize(2, 'item')).toBe('2 items');
    expect(pluralize(2, 'box', 'boxes')).toBe('2 boxes');
  });

  it('hashString is deterministic and returns an unsigned 32-bit value', () => {
    expect(hashString('')).toBe(2166136261);
    expect(hashString('skyfiles')).toBe(hashString('skyfiles'));
    expect(hashString('skyfiles')).not.toBe(hashString('skyfilez'));
    const h = hashString('product-demo.mp4');
    expect(h).toBeGreaterThanOrEqual(0);
    expect(h).toBeLessThanOrEqual(0xffffffff);
  });

  it('modKey labels the keyboard shortcut per platform', () => {
    expect(modKey('macos')).toBe('\u2318');
    expect(modKey('windows')).toBe('Ctrl');
    expect(modKey('linux')).toBe('Ctrl');
  });

  it('titleCase upper-cases word initials only', () => {
    expect(titleCase('hello world')).toBe('Hello World');
    expect(titleCase('skyFiles banner')).toBe('SkyFiles Banner');
    expect(titleCase('')).toBe('');
  });
});
