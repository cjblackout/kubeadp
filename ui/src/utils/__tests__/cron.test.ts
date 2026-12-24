import { describe, it, expect } from 'vitest';
import { validateCronExpression, nextCronRuns } from '../cron';

const VALID = [
  '0 9 * * *',
  '0 9 * * MON',
  '0 9 * * SUN',
  '0 9 * * 7',
  '0 9 * * ?',
  '0 9 * * 1-5',
  '0 9 * * MON-FRI',
  '0 9 * * 1,3,5',
  '1-10/2 * * * *',
  '*/15 0-12 * * 1-5',
  '0 9 * JAN *',
  '59 23 31 12 0',
];

const INVALID = [
  '',
  '   ',
  '@daily',
  '@midnight',
  '@every 1h',
  '0 9 * *',
  '0 9 * * * *',
  '61 * * * *',
  '60 9 * * *',
  '0 9 * * 8',
  '0 9 * 13 *',
  '0 9 * 0 *',
  '-1 9 * * *',
  'a b c d e',
  '0 9 31 2 *',
];

describe('validateCronExpression', () => {
  it.each(VALID)('accepts %s', (expr) => {
    expect(validateCronExpression(expr)).toBeNull();
  });

  it.each(INVALID)('rejects %s', (expr) => {
    expect(validateCronExpression(expr)).not.toBeNull();
  });

  it('distinguishes the wrong field count from a bad field value', () => {
    expect(validateCronExpression('0 9 * *')).toBe(
      'Expected exactly 5 fields: minute, hour, day, month, weekday.',
    );
    expect(validateCronExpression('61 * * * *')).toBe('Invalid cron expression.');
  });
});

describe('nextCronRuns', () => {
  it('computes the runs in the given time zone', () => {
    // 2026-12-24T00:00:00Z is 09:00 in Asia/Tokyo, so the next 09:00 JST
    // run is 2026-12-25T00:00:00Z.
    expect(nextCronRuns('0 9 * * *', 'Asia/Tokyo', 2, new Date('2026-12-24T00:00:00Z'))).toEqual([
      new Date('2026-12-25T00:00:00Z'),
      new Date('2026-12-26T00:00:00Z'),
    ]);
  });

  it('defaults to UTC when no time zone is given', () => {
    expect(nextCronRuns('0 9 * * *', undefined, 2, new Date('2026-12-24T00:00:00Z'))).toEqual([
      new Date('2026-12-24T09:00:00Z'),
      new Date('2026-12-25T09:00:00Z'),
    ]);
  });

  it('honours ranges with steps', () => {
    expect(nextCronRuns('1-10/2 * * * *', undefined, 2, new Date('2026-12-24T01:00:00Z'))).toEqual([
      new Date('2026-12-24T01:01:00Z'),
      new Date('2026-12-24T01:03:00Z'),
    ]);
  });

  it('returns an empty list for invalid expressions', () => {
    expect(nextCronRuns('@daily', undefined, 5)).toEqual([]);
    expect(nextCronRuns('0 9 * *', undefined, 5)).toEqual([]);
  });
});
