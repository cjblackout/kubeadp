import { describe, it, expect, vi } from 'vitest';

vi.mock('../LogScreen', () => ({ LogScreen: () => null }));

import { mergeTail, formatLogEvent } from '../SessionLog';

const ids = (lines: Array<{ id: string }>) => lines.map((l) => l.id).join(',');
const texts = (lines: Array<{ text: string }>) => lines.map((l) => l.text).join(',');

describe('mergeTail', () => {
  it('keeps the ids of the lines that are still in the tail and numbers the new ones', () => {
    const first = mergeTail([], ['a', 'b', 'c']);
    expect(ids(first)).toBe('1,2,3');
    const moved = mergeTail(first, ['b', 'c', 'd']);
    expect(ids(moved)).toBe('2,3,4');
    expect(texts(moved)).toBe('b,c,d');
    expect(ids(mergeTail(moved, ['b', 'c', 'd']))).toBe('2,3,4');
  });

  it('starts over with new ids when nothing of the shown lines is left', () => {
    const next = mergeTail(mergeTail([], ['a', 'b']), ['x', 'y']);
    expect(ids(next)).toBe('3,4');
    expect(texts(next)).toBe('x,y');
  });

  it('handles repeated lines and an empty log', () => {
    const same = mergeTail(mergeTail([], ['a', 'a', 'a']), ['a', 'a', 'a', 'b']);
    expect(texts(same)).toBe('a,a,a,b');
    expect(ids(same)).toBe('1,2,3,4');
    expect(mergeTail(same, [])).toEqual([]);
  });
});

describe('formatLogEvent', () => {
  it('turns a JSON event line into a readable row with verb, message and extras', () => {
    const row = formatLogEvent(
      JSON.stringify({ time: '2026-12-30T09:00:00Z', level: 'info', component: 'session', event: 'turn_started', session: 'sess-1', message: 'Turn 2 started', model: 'deepseek-v4' }),
    );
    expect(row).toContain('2026-12-30T09:00:00Z');
    expect(row).toContain('TURN STARTED');
    expect(row).toContain('Turn 2 started');
    expect(row).toContain('model=deepseek-v4');
    // The session identity is not repeated as an extra field.
    expect(row).not.toContain('session=sess-1');
  });

  it('renders a full event with all common extras', () => {
    const row = formatLogEvent(
      JSON.stringify({ time: '2026-12-30T09:05:00Z', level: 'info', component: 'session', event: 'turn_finished', session: 'sess-1', message: 'Turn 1 finished', duration_ms: 295000, exit_code: 0 }),
    );
    expect(row).toContain('TURN FINISHED');
    expect(row).toContain('duration_ms=295000');
    expect(row).toContain('exit_code=0');
  });

  it('passes non-JSON lines through unchanged', () => {
    expect(formatLogEvent('legacy plain text')).toBe('legacy plain text');
    expect(formatLogEvent('{ not json')).toBe('{ not json');
  });

  it('passes through JSON that is not a session event object', () => {
    const raw = JSON.stringify({ foo: 'bar' });
    expect(formatLogEvent(raw)).toBe(raw);
  });
});
