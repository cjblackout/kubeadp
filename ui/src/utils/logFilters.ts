import { lineSource, type LogLine } from './logTypes';
import { LEVEL_ORDER } from './parseLogLine';
import { formatDateAndTime, formatTimeOfDay, sameLocalDay } from './time';

// Time ranges offered by the filter bar; "all" sends no sinceSeconds.
export type LogTimeRange = 'all' | '5m' | '15m' | '1h' | '6h' | '24h';

export const TIME_RANGE_SECONDS: Record<Exclude<LogTimeRange, 'all'>, number> = {
  '5m': 300,
  '15m': 900,
  '1h': 3600,
  '6h': 21600,
  '24h': 86400,
};

export const TIME_RANGES: { value: LogTimeRange; label: string }[] = [
  { value: '5m', label: 'Last 5 minutes' },
  { value: '15m', label: 'Last 15 minutes' },
  { value: '1h', label: 'Last 1 hour' },
  { value: '6h', label: 'Last 6 hours' },
  { value: '24h', label: 'Last 24 hours' },
  { value: 'all', label: 'All time' },
];

// Minimum-level options (picking Debug shows every level).
export const MIN_LEVELS: { value: string; label: string }[] = [
  { value: 'debug', label: 'Debug' },
  { value: 'info', label: 'Info' },
  { value: 'warn', label: 'Warn' },
  { value: 'error', label: 'Error' },
];

/** Choices for the lines kept and shown; the server sends at most 5000. */
export const MAX_LINES_OPTIONS = [200, 500, 1000, 2000, 5000];
export const DEFAULT_MAX_LINES = 1000;

export interface LogFilters {
  /** Selected source ids; empty means the default (all control-plane). */
  sources: string[];
  /** Minimum level to show: debug, info, warn or error. */
  minLevel: string;
  /** Substring matched against the object. */
  object: string;
  /** Substring matched against the job name. */
  job: string;
  /** Substring matched against the session name. */
  session: string;
  /** Time range, passed to the server as sinceSeconds. */
  timeRange: LogTimeRange;
  /** Plain-text or regular-expression match over the line. */
  text: string;
  /** Whether the text filter is a regular expression. */
  textIsRegex: boolean;
  /** Field key of the key=value filter. */
  fieldKey: string;
  /** Field value of the key=value filter (substring). */
  fieldValue: string;
}

export const DEFAULT_FILTERS: LogFilters = {
  sources: [],
  minLevel: 'info',
  object: '',
  job: '',
  session: '',
  timeRange: 'all',
  text: '',
  textIsRegex: false,
  fieldKey: '',
  fieldValue: '',
};

const TIME_RANGE_VALUES = new Set<string>(TIME_RANGES.map((t) => t.value));

// Read the filters from the URL query so a link reopens the same view.
export function parseLogFilters(sp: URLSearchParams): LogFilters {
  const sources = (sp.get('src') ?? '')
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean);
  const minLevel = sp.get('level') ?? DEFAULT_FILTERS.minLevel;
  const range = sp.get('range') ?? DEFAULT_FILTERS.timeRange;
  return {
    sources,
    minLevel,
    object: sp.get('object') ?? '',
    job: sp.get('job') ?? '',
    session: sp.get('session') ?? '',
    timeRange: TIME_RANGE_VALUES.has(range) ? (range as LogTimeRange) : 'all',
    text: sp.get('text') ?? '',
    textIsRegex: sp.get('re') === '1',
    fieldKey: sp.get('fkey') ?? '',
    fieldValue: sp.get('fval') ?? '',
  };
}

// Write the non-default filter values back to the URL query.
export function logFiltersToParams(f: LogFilters): Record<string, string> {
  const out: Record<string, string> = {};
  if (f.sources.length) out.src = f.sources.join(',');
  if (f.minLevel !== DEFAULT_FILTERS.minLevel) out.level = f.minLevel;
  if (f.object) out.object = f.object;
  if (f.job) out.job = f.job;
  if (f.session) out.session = f.session;
  if (f.timeRange !== 'all') out.range = f.timeRange;
  if (f.text) {
    out.text = f.text;
    if (f.textIsRegex) out.re = '1';
  }
  if (f.fieldKey) {
    out.fkey = f.fieldKey;
    if (f.fieldValue) out.fval = f.fieldValue;
  }
  return out;
}

// The full log view state: the filters plus the previous-container and
// container selection (both affect which log is loaded). Follow is a live
// view state and is not kept in the URL (a link reopens following).
export interface LogViewState {
  filters: LogFilters;
  previous: boolean;
  container: string;
  /** Lines loaded per source, kept per level and shown. */
  maxLines: number;
}

export function parseLogViewState(sp: URLSearchParams): LogViewState {
  return {
    filters: parseLogFilters(sp),
    previous: sp.get('prev') === '1',
    container: sp.get('container') ?? '',
    maxLines: MAX_LINES_OPTIONS.find((n) => String(n) === sp.get('max')) ?? DEFAULT_MAX_LINES,
  };
}

export function logViewStateToParams(vs: LogViewState): Record<string, string> {
  const out = logFiltersToParams(vs.filters);
  if (vs.previous) out.prev = '1';
  if (vs.container) out.container = vs.container;
  if (vs.maxLines !== DEFAULT_MAX_LINES) out.max = String(vs.maxLines);
  return out;
}

function cellValue(value: unknown): string {
  if (value === null || value === undefined) return '';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
}

/** Whether the string compiles as a (case-insensitive) regular expression. */
export function isValidRegex(s: string): boolean {
  try {
    new RegExp(s, 'i');
    return true;
  } catch {
    return false;
  }
}

/** The remaining fields of a line as a "key=value key=value" string. */
export function fieldsToText(line: LogLine): string {
  if (!line.fields) return '';
  return Object.entries(line.fields)
    .map(([k, v]) => `${k}=${cellValue(v)}`)
    .join(' ');
}

/**
 * Plain text of one line, as shown in the screen and given by copy/download:
 * time, level, source, object, message, then the remaining fields.
 */
export function lineToText(line: LogLine): string {
  const parts = [
    line.time ? formatLineTime(line.time) : '',
    line.level.toUpperCase(),
    lineSource(line),
    line.object ?? '',
    line.text,
    fieldsToText(line),
  ];
  return parts.filter((p) => p !== '').join('  ');
}

export function formatLineTime(ts?: string): string {
  if (!ts) return '';
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return ts;
  const ms = `.${String(d.getMilliseconds()).padStart(3, '0')}`;
  return sameLocalDay(d, new Date()) ? `${formatTimeOfDay(d)}${ms}` : `${formatDateAndTime(d)}${ms}`;
}

/** Local calendar day key of a log line's timestamp, or null if unparseable. */
export function lineDayKey(ts?: string): string | null {
  if (!ts) return null;
  const d = new Date(ts);
  return Number.isNaN(d.getTime()) ? null : d.toISOString().slice(0, 10);
}

/**
 * Combine every active filter with AND. The text filter is a plain substring
 * or (when textIsRegex) a case-insensitive regular expression; an invalid
 * expression matches nothing and is marked by the caller.
 */
export function filterLogLines(lines: LogLine[], f: LogFilters): LogLine[] {
  const minOrd = LEVEL_ORDER[f.minLevel] ?? 0;
  let textRe: RegExp | null = null;
  if (f.textIsRegex && f.text) {
    try {
      textRe = new RegExp(f.text, 'i');
    } catch {
      textRe = null;
    }
  }
  const object = f.object.trim().toLowerCase();
  const job = f.job.trim().toLowerCase();
  const session = f.session.trim().toLowerCase();
  const text = f.text.trim().toLowerCase();
  const fieldKey = f.fieldKey.trim();
  const fieldValue = f.fieldValue.trim().toLowerCase();
  return lines.filter((line) => {
    if ((LEVEL_ORDER[line.level] ?? 1) < minOrd) return false;
    if (object && !(line.object ?? '').toLowerCase().includes(object)) return false;
    if (job && !(line.job?.name ?? '').toLowerCase().includes(job)) return false;
    if (session && !(line.session?.name ?? '').toLowerCase().includes(session)) return false;
    if (text) {
      const haystack = [
        line.text,
        line.component ?? '',
        line.object ?? '',
        line.agent ?? '',
        fieldsToText(line),
      ]
        .join(' ')
        .toLowerCase();
      if (textRe) {
        if (!textRe.test([line.text, line.component ?? '', line.object ?? '', line.agent ?? '', fieldsToText(line)].join(' '))) return false;
      } else if (!haystack.includes(text)) {
        return false;
      }
    }
    if (fieldKey) {
      const v = line.fields?.[fieldKey];
      if (v === undefined) return false;
      if (fieldValue && !cellValue(v).toLowerCase().includes(fieldValue)) return false;
    }
    return true;
  });
}

// A filter chip: one per active (non-default) filter, removable by the reader.
export interface FilterChip {
  key: string;
  label: string;
}

const labelOf = (options: { value: string; label: string }[], value: string) =>
  options.find((o) => o.value === value)?.label ?? value;

export function filterChips(f: LogFilters, sourceLabel: (id: string) => string): FilterChip[] {
  const chips: FilterChip[] = [];
  for (const id of f.sources) chips.push({ key: `src:${id}`, label: `Source: ${sourceLabel(id)}` });
  if (f.minLevel !== DEFAULT_FILTERS.minLevel) chips.push({ key: 'level', label: `Level: ${labelOf(MIN_LEVELS, f.minLevel)}` });
  if (f.object) chips.push({ key: 'object', label: `Object: ${f.object}` });
  if (f.job) chips.push({ key: 'job', label: `Job: ${f.job}` });
  if (f.session) chips.push({ key: 'session', label: `Session: ${f.session}` });
  if (f.timeRange !== 'all') chips.push({ key: 'range', label: `Time: ${labelOf(TIME_RANGES, f.timeRange)}` });
  if (f.text) chips.push({ key: 'text', label: `Text: ${f.textIsRegex ? `/${f.text}/` : f.text}` });
  if (f.fieldKey) chips.push({ key: 'field', label: `Field: ${f.fieldKey}${f.fieldValue ? `=${f.fieldValue}` : ''}` });
  return chips;
}

// Remove one chip's filter, returning the next filter state.
export function removeChip(f: LogFilters, key: string): LogFilters {
  const [kind, ...rest] = key.split(':');
  const value = rest.join(':');
  switch (kind) {
    case 'src':
      return { ...f, sources: f.sources.filter((s) => s !== value) };
    case 'level':
      return { ...f, minLevel: DEFAULT_FILTERS.minLevel };
    case 'object':
      return { ...f, object: '' };
    case 'job':
      return { ...f, job: '' };
    case 'session':
      return { ...f, session: '' };
    case 'range':
      return { ...f, timeRange: 'all' };
    case 'text':
      return { ...f, text: '', textIsRegex: false };
    case 'field':
      return { ...f, fieldKey: '', fieldValue: '' };
    default:
      return f;
  }
}
