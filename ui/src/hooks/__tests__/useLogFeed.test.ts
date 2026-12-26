// Copyright Contributors to the kubeadp project

import { describe, expect, it } from 'vitest';
import { EMPTY_FEED, logFeedReducer, trimLines } from '../useLogFeed';
import type { LogLine } from '../../utils/logTypes';

const lines = (level: string, from: number, count: number): LogLine[] =>
  Array.from({ length: count }, (_, i) => ({
    id: `${level}${from + i}`,
    level,
    text: 'x',
    time: new Date(Date.UTC(2026, 0, 1) + (from + i) * 1000).toISOString(),
  }));

describe('log feed', () => {
  it('keeps the newest lines of every level', () => {
    const kept = trimLines([...lines('error', 0, 1), ...lines('debug', 1, 10)], 3);
    expect(kept.map((l) => l.id)).toEqual(['error0', 'debug8', 'debug9', 'debug10']);
  });

  it('shows the same lines while paused, however many arrive', () => {
    let s = logFeedReducer(EMPTY_FEED, { type: 'lines', lines: lines('info', 0, 3), max: 3 });
    s = logFeedReducer(s, { type: 'pause' });
    const frozen = s.paused!.lines;
    s = logFeedReducer(s, { type: 'lines', lines: lines('info', 3, 100), max: 3 });
    expect(s.paused!.lines).toBe(frozen);
    expect(s.received - s.paused!.received).toBe(100);
    expect(s.lines).toHaveLength(3);
    s = logFeedReducer(s, { type: 'resume' });
    expect(s.paused).toBeNull();
    expect(s.lines[2].id).toBe('info102');
  });
});
