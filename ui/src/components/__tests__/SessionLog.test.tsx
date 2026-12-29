import { describe, it, expect, vi } from 'vitest';

vi.mock('../LogScreen', () => ({ LogScreen: () => null }));

import { mergeTail } from '../SessionLog';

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
