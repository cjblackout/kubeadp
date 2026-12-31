// Relative time formatting utilities

const MINUTE = 60;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const WEEK = 7 * DAY;
const MONTH = 30 * DAY;
const YEAR = 365 * DAY;

const UNITS: [number, string][] = [
  [YEAR, 'year'],
  [MONTH, 'month'],
  [WEEK, 'week'],
  [DAY, 'day'],
  [HOUR, 'hour'],
  [MINUTE, 'minute'],
  [1, 'second'],
];

/** A distance in time in its largest unit: "1 minute", "2 weeks". */
function distance(seconds: number): string {
  const [size, unit] = UNITS.find(([s]) => seconds >= s) ?? UNITS[UNITS.length - 1];
  const n = Math.floor(seconds / size);
  return `${n} ${unit}${n === 1 ? '' : 's'}`;
}

/** Seconds from a date to now; negative for a date in the future, null for no date. */
function secondsSince(date: string | Date): number | null {
  const d = typeof date === 'string' ? new Date(date) : date;
  return Number.isNaN(d.getTime()) ? null : Math.floor((Date.now() - d.getTime()) / 1000);
}

/** A point in time relative to now: "3 minutes ago", "in 2 hours", "just now". */
export function formatRelativeTime(date: string | Date): string {
  const seconds = secondsSince(date);
  if (seconds === null) return '';
  if (Math.abs(seconds) <= 5) return 'just now';
  return seconds < 0 ? `in ${distance(-seconds)}` : `${distance(seconds)} ago`;
}

/** The age of an object: "2 weeks". */
export function formatAge(date: string | Date): string {
  const seconds = secondsSince(date);
  return seconds === null ? '' : distance(Math.max(0, seconds));
}

/** Format a number of seconds as `42s`, `3m 5s`, `2h 10m` or `3d 4h`. */
export function formatSeconds(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m ${s % 60}s`;
  if (s < 86400) return `${Math.floor(s / 3600)}h ${Math.floor((s % 3600) / 60)}m`;
  return `${Math.floor(s / 86400)}d ${Math.floor((s % 86400) / 3600)}h`;
}

/**
 * Format a date as a full date and time string in the browser's time zone.
 */
export function formatFullTime(date: string | Date): string {
  return formatDateTime(date);
}

const pad2 = (n: number) => String(n).padStart(2, '0');

/** Local calendar day of a date as `YYYY-MM-DD`. */
export function localDayKey(d: Date): string {
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

/** `HH:mm:ss` in the browser's time zone. */
export function formatTimeOfDay(d: Date): string {
  return `${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

/** `YYYY-MM-DD HH:mm:ss` in the browser's time zone. */
export function formatDateAndTime(d: Date): string {
  return `${localDayKey(d)} ${formatTimeOfDay(d)}`;
}

/**
 * Date and time text for the console, shown in the browser's time zone with a
 * 24-hour clock.
 */
export function formatDateTime(date: string | Date): string {
  const d = typeof date === 'string' ? new Date(date) : date;
  if (Number.isNaN(d.getTime())) return '';
  return formatDateAndTime(d);
}

/** Whether two dates fall on the same local calendar day. */
export function sameLocalDay(a: Date, b: Date): boolean {
  return localDayKey(a) === localDayKey(b);
}

/** Full ISO 8601 timestamp, for tooltips. */
export function formatISODate(date: string | Date): string {
  const d = typeof date === 'string' ? new Date(date) : date;
  return Number.isNaN(d.getTime()) ? '' : d.toISOString();
}

/**
 * Calendar date text (e.g. "Mon, 5 Jan") in a given time zone, for schedule
 * previews. Keeps the zone-aware formatting in the shared date utilities.
 */
export function formatDateInTimeZone(date: Date, timeZone?: string): string {
  return date.toLocaleDateString('en-GB', {
    timeZone: timeZone || 'UTC',
    weekday: 'short',
    month: 'short',
    day: 'numeric',
  });
}

/**
 * Clock time text (24 hour, e.g. "09:05") in a given time zone, for schedule
 * previews. Keeps the zone-aware formatting in the shared date utilities.
 */
export function formatTimeInTimeZone(date: Date, timeZone?: string): string {
  return date.toLocaleTimeString('en-GB', {
    timeZone: timeZone || 'UTC',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}
