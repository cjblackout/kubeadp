import { describe, it, expect } from 'vitest';
import type { LogLine } from '../logTypes';
import {
  type LogFilters,
  DEFAULT_FILTERS,
  parseLogFilters,
  logFiltersToParams,
  parseLogViewState,
  logViewStateToParams,
  filterLogLines,
  filterChips,
  removeChip,
  lineToText,
  formatLineTime,
  isValidRegex,
  TIME_RANGE_SECONDS,
} from '../logFilters';

const F = (patch: Partial<LogFilters>): LogFilters => ({ ...DEFAULT_FILTERS, ...patch });

const line = (patch: Partial<LogLine>): LogLine => ({
  id: Math.random().toString(36).slice(2),
  level: 'info',
  text: 'hello',
  ...patch,
});

describe('filter URL state', () => {
  it('round-trips the non-default filters', () => {
    const f = F({
      sources: ['pod:a', 'agent:b'],
      minLevel: 'warn',
      object: 'my',
      job: 'job',
      session: 'sess',
      timeRange: '1h',
      text: 'boom',
      textIsRegex: true,
      fieldKey: 'status',
      fieldValue: '500',
    });
    const params = logFiltersToParams(f);
    const parsed = parseLogFilters(new URLSearchParams(params));
    expect(parsed).toEqual(f);
  });

  it('omits default values', () => {
    const params = logFiltersToParams(DEFAULT_FILTERS);
    expect(Object.keys(params)).toEqual([]);
  });

  it('keeps previous and container in the view state', () => {
    const vs = { filters: DEFAULT_FILTERS, previous: true, container: 'sidecar', maxLines: 200 };
    const params = logViewStateToParams(vs);
    expect(params.prev).toBe('1');
    expect(params.container).toBe('sidecar');
    const parsed = parseLogViewState(new URLSearchParams(params));
    expect(parsed.previous).toBe(true);
    expect(parsed.container).toBe('sidecar');
    expect(parsed.maxLines).toBe(200);
    expect(parseLogViewState(new URLSearchParams('max=7')).maxLines).toBe(1000);
  });
});

describe('filterLogLines (AND of all filters)', () => {
  const lines: LogLine[] = [
    line({ id: 'a', level: 'debug', component: 'worker', text: 'starting' }),
    line({ id: 'b', level: 'info', component: 'server', object: 'default/agent-a', text: 'ok' }),
    line({ id: 'c', level: 'warn', component: 'worker', object: 'default/agent-b', text: 'slow', job: { namespace: 'default', name: 'job-1' } }),
    line({ id: 'd', level: 'error', component: 'git', text: 'fetch failed', fields: { status: 500 } }),
    line({ id: 'e', level: 'info', component: 'hindsight', session: { namespace: 'default', name: 'sess-9' }, text: 'recorded' }),
  ];

  it('filters by minimum level', () => {
    expect(filterLogLines(lines, F({ minLevel: 'warn' })).map((l) => l.id)).toEqual(['c', 'd']);
  });

  it('filters by object substring', () => {
    expect(filterLogLines(lines, F({ object: 'agent-a' })).map((l) => l.id)).toEqual(['b']);
  });

  it('filters by job name', () => {
    expect(filterLogLines(lines, F({ job: 'job-1' })).map((l) => l.id)).toEqual(['c']);
  });

  it('filters by session name', () => {
    expect(filterLogLines(lines, F({ session: 'sess-9' })).map((l) => l.id)).toEqual(['e']);
  });

  it('combines level and object with AND', () => {
    expect(filterLogLines(lines, F({ minLevel: 'warn', object: 'agent-b' })).map((l) => l.id)).toEqual(['c']);
  });

  it('does a plain text search over message, source and fields', () => {
    expect(filterLogLines(lines, F({ text: 'fetch' })).map((l) => l.id)).toEqual(['d']);
    expect(filterLogLines(lines, F({ text: 'git' })).map((l) => l.id)).toEqual(['d']);
  });

  it('does a regex text search', () => {
    expect(filterLogLines(lines, F({ text: 'fail|slow', textIsRegex: true })).map((l) => l.id)).toEqual(['c', 'd']);
  });

  it('an invalid regex matches nothing', () => {
    expect(filterLogLines(lines, F({ text: '([a-z', textIsRegex: true }))).toEqual([]);
  });

  it('filters by a field key=value', () => {
    expect(filterLogLines(lines, F({ fieldKey: 'status' })).map((l) => l.id)).toEqual(['d']);
    expect(filterLogLines(lines, F({ fieldKey: 'status', fieldValue: '500' })).map((l) => l.id)).toEqual(['d']);
    expect(filterLogLines(lines, F({ fieldKey: 'status', fieldValue: '404' }))).toEqual([]);
  });
});

describe('filter chips', () => {
  it('lists one chip per active filter', () => {
    const f = F({ sources: ['pod:a'], minLevel: 'error', object: 'x', text: 'y' });
    const chips = filterChips(f, (id) => `label-${id}`);
    expect(chips.map((c) => c.key)).toEqual(['src:pod:a', 'level', 'object', 'text']);
    expect(chips[0].label).toBe('Source: label-pod:a');
  });

  it('removes one chip', () => {
    const f = F({ minLevel: 'error', object: 'x' });
    const next = removeChip(f, 'level');
    expect(next.minLevel).toBe(DEFAULT_FILTERS.minLevel);
    expect(next.object).toBe('x');
  });
});

describe('lineToText', () => {
  it('renders time, level, source, object, message and fields', () => {
    const l = line({
      time: '2026-12-24T10:00:00.123Z',
      level: 'error',
      component: 'server',
      object: 'default/a',
      text: 'boom',
      fields: { status: 500 },
    });
    expect(lineToText(l)).toContain('ERROR');
    expect(lineToText(l)).toContain('server');
    expect(lineToText(l)).toContain('default/a');
    expect(lineToText(l)).toContain('boom');
    expect(lineToText(l)).toContain('status=500');
  });

  it('prefers the agent as the source', () => {
    const l = line({ agent: 'agent-x', component: 'worker', text: 'hi' });
    expect(lineToText(l)).toContain('agent-x');
  });
});

describe('helpers', () => {
  it('isValidRegex', () => {
    expect(isValidRegex('a.*')).toBe(true);
    expect(isValidRegex('([a-z')).toBe(false);
  });
  it('time ranges map to sinceSeconds', () => {
    expect(TIME_RANGE_SECONDS['5m']).toBe(300);
    expect(TIME_RANGE_SECONDS['24h']).toBe(86400);
  });
});

describe('formatLineTime', () => {
  it('shows date and time for a line that is not from today', () => {
    expect(formatLineTime('2020-01-02T03:04:05.678Z')).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3}$/);
  });

  it('shows only the time for a line from today', () => {
    const t = formatLineTime(new Date().toISOString());
    expect(t).toMatch(/^\d{2}:\d{2}:\d{2}\.\d{3}$/);
  });

  it('returns the raw value when the timestamp cannot be parsed', () => {
    expect(formatLineTime('nope')).toBe('nope');
  });
});
