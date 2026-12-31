import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import {
  formatAge,
  formatRelativeTime,
  formatFullTime,
  formatDateTime,
  formatTimeOfDay,
  formatDateAndTime,
  sameLocalDay,
  localDayKey,
  formatISODate,
} from '../time';

describe('time utilities', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-02-13T12:00:00Z'));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  describe('formatRelativeTime', () => {
    it('returns "just now" for times within 5 seconds', () => {
      const date = new Date('2026-02-13T11:59:57Z');
      expect(formatRelativeTime(date)).toBe('just now');
    });

    it('returns "just now" for near-future times within 5 seconds', () => {
      const date = new Date('2026-02-13T12:00:03Z');
      expect(formatRelativeTime(date)).toBe('just now');
    });

    it('returns "in X seconds" for future times beyond 5 seconds', () => {
      const date = new Date('2026-02-13T12:00:10Z');
      expect(formatRelativeTime(date)).toBe('in 10 seconds');
    });

    it('returns "in X minutes" for future times in minutes', () => {
      const date = new Date('2026-02-13T12:05:00Z');
      expect(formatRelativeTime(date)).toBe('in 5 minutes');
    });

    it('returns "in X hours" for future times in hours', () => {
      const date = new Date('2026-02-13T15:00:00Z');
      expect(formatRelativeTime(date)).toBe('in 3 hours');
    });

    it('returns seconds ago for times between 6-59 seconds', () => {
      const date = new Date('2026-02-13T11:59:30Z');
      expect(formatRelativeTime(date)).toBe('30 seconds ago');
    });

    it('returns minutes ago', () => {
      const date = new Date('2026-02-13T11:55:00Z');
      expect(formatRelativeTime(date)).toBe('5 minutes ago');
    });

    it('returns hours ago', () => {
      const date = new Date('2026-02-13T09:00:00Z');
      expect(formatRelativeTime(date)).toBe('3 hours ago');
    });

    it('returns days ago', () => {
      const date = new Date('2026-02-11T12:00:00Z');
      expect(formatRelativeTime(date)).toBe('2 days ago');
    });

    it('returns weeks ago', () => {
      const date = new Date('2026-01-30T12:00:00Z');
      expect(formatRelativeTime(date)).toBe('2 weeks ago');
    });

    it('returns months ago', () => {
      const date = new Date('2025-11-13T12:00:00Z');
      expect(formatRelativeTime(date)).toBe('3 months ago');
    });

    it('returns years ago', () => {
      const date = new Date('2025-02-13T12:00:00Z');
      expect(formatRelativeTime(date)).toBe('1 year ago');
    });

    it('accepts string dates', () => {
      expect(formatRelativeTime('2026-02-13T11:55:00Z')).toBe('5 minutes ago');
    });
  });

  describe('formatAge', () => {
    it('writes the unit in full and without "ago"', () => {
      expect(formatAge('2026-01-30T12:00:00Z')).toBe('2 weeks');
      expect(formatAge('2026-02-13T11:00:00Z')).toBe('1 hour');
      expect(formatAge('2026-02-13T12:00:30Z')).toBe('0 seconds');
    });
  });

  describe('formatFullTime', () => {
    it('returns a locale string for a Date object', () => {
      const date = new Date('2026-02-13T12:00:00Z');
      const result = formatFullTime(date);
      expect(typeof result).toBe('string');
      expect(result.length).toBeGreaterThan(0);
    });

    it('accepts string dates', () => {
      const result = formatFullTime('2026-02-13T12:00:00Z');
      expect(typeof result).toBe('string');
      expect(result.length).toBeGreaterThan(0);
    });
  });

  describe('date formatting', () => {
    it('formats a local time of day as HH:mm:ss', () => {
      const d = new Date(2026, 1, 13, 9, 5, 3); // local 09:05:03
      expect(formatTimeOfDay(d)).toBe('09:05:03');
    });

    it('pads single digit hours, minutes and seconds', () => {
      const d = new Date(2026, 1, 13, 1, 2, 6);
      expect(formatTimeOfDay(d)).toBe('01:02:06');
    });

    it('formats a local day key as YYYY-MM-DD', () => {
      const d = new Date(2026, 11, 5); // December 5
      expect(localDayKey(d)).toBe('2026-12-05');
    });

    it('combines date and time', () => {
      const d = new Date(2026, 11, 5, 21, 30, 45);
      expect(formatDateAndTime(d)).toBe('2026-12-05 21:30:45');
    });

    it('formats a full date and time string', () => {
      expect(formatDateTime('2026-12-05T21:30:45Z')).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);
    });

    it('returns an empty string for invalid dates', () => {
      expect(formatDateTime('not-a-date')).toBe('');
      expect(formatISODate('not-a-date')).toBe('');
    });

    it('compares local calendar days', () => {
      expect(sameLocalDay(new Date(2026, 0, 1, 23, 59), new Date(2026, 0, 1, 0, 1))).toBe(true);
      expect(sameLocalDay(new Date(2026, 0, 1, 23, 59), new Date(2026, 0, 2, 0, 1))).toBe(false);
    });

    it('formats a full ISO timestamp', () => {
      expect(formatISODate('2026-12-05T21:30:45Z')).toBe('2026-12-05T21:30:45.000Z');
    });
  });
});
