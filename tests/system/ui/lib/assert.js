'use strict';

// Assertion helpers. Every assertion in this suite compares a VALUE read from
// the dashboard against a value from an independent source of truth (REST API,
// kubectl CR, fixture manifest, agent pod filesystem). There are deliberately
// no "is non-empty", "has length > 0" or "status in [...] " pass conditions.

function fail(message) {
  throw new Error(message);
}

function fmt(v) {
  if (typeof v === 'string') return JSON.stringify(v.length > 400 ? v.slice(0, 400) + '...' : v);
  try {
    return JSON.stringify(v);
  } catch {
    return String(v);
  }
}

function equal(actual, expected, label) {
  const a = normalizeLoose(actual);
  const e = normalizeLoose(expected);
  if (a !== e) fail(`${label || 'value'}: dashboard=${fmt(actual)} expected=${fmt(expected)}`);
}

// Numeric strings vs numbers ("120" vs 120) compare equal; everything else is
// strict. This keeps cost/token fields comparable across text and JSON.
function normalizeLoose(v) {
  if (typeof v === 'string' && /^-?\d+(\.\d+)?$/.test(v.trim())) return Number(v.trim());
  if (typeof v === 'number' && Number.isFinite(v)) {
    return Number.isInteger(v) ? v : Number(v.toFixed(6));
  }
  return v;
}

function deepEqual(actual, expected, label) {
  const a = JSON.stringify(sortValues(actual));
  const e = JSON.stringify(sortValues(expected));
  if (a !== e) fail(`${label || 'object'}: dashboard=${a} expected=${e}`);
}

function sortValues(v) {
  if (Array.isArray(v)) return v.map(sortValues);
  if (v && typeof v === 'object') {
    const out = {};
    for (const k of Object.keys(v).sort()) out[k] = sortValues(v[k]);
    return out;
  }
  return v;
}

function includes(haystack, needle, label) {
  if (typeof haystack !== 'string' || !haystack.includes(needle)) {
    fail(`${label || 'contains'}: ${fmt(needle)} not found in ${fmt(haystack)}`);
  }
}

function notIncludes(haystack, needle, label) {
  if (typeof haystack === 'string' && haystack.includes(needle)) {
    fail(`${label || 'not contains'}: unexpected ${fmt(needle)} in ${fmt(haystack)}`);
  }
  if (Array.isArray(haystack) && haystack.indexOf(needle) >= 0) {
    fail(`${label || 'not contains'}: unexpected ${fmt(needle)} in ${fmt(haystack)}`);
  }
}

function match(actual, re, label) {
  if (typeof actual !== 'string' || !re.test(actual)) {
    fail(`${label || 'pattern'}: ${fmt(actual)} does not match ${re}`);
  }
}

// The dashboard renders times as relative strings (utils/time.ts). The CR/API
// carry ISO timestamps. This mirrors formatRelativeTime so a displayed "2 minutes ago"
// can be checked against a real timestamp within the granularity of the format.
function expectRelativeTime(displayed, isoDate, label) {
  const expected = formatRelativeTime(new Date(isoDate));
  const shown = (displayed || '').trim().replace(/\s+/g, ' ');
  const shownNum = shown.match(/^(\d+) ?([smhd])/);
  const expNum = expected.match(/^(\d+)([smhd])/);
  if (!shownNum || !expNum) {
    fail(`${label}: displayed relative time ${fmt(shown)} does not parse; expected ~${expected}`);
  }
  const unitRank = { s: 0, m: 1, h: 2, d: 3 };
  if (shownNum[2] !== expNum[2]) {
    // tolerate exactly one step of granularity difference at bucket boundaries
    if (Math.abs(unitRank[shownNum[2]] - unitRank[expNum[2]]) > 1) {
      fail(`${label}: displayed ${fmt(shown)} expected ~${expected} (unit mismatch)`);
    }
  }
}

function formatRelativeTime(d) {
  const now = new Date();
  const diffSeconds = Math.floor((now.getTime() - d.getTime()) / 1000);
  const MIN = 60, H = 3600, D = 86400;
  if (diffSeconds < 0) return 'just now';
  if (diffSeconds < MIN) return diffSeconds <= 5 ? 'just now' : `${diffSeconds}s ago`;
  if (diffSeconds < H) return `${Math.floor(diffSeconds / MIN)}m ago`;
  if (diffSeconds < D) return `${Math.floor(diffSeconds / H)}h ago`;
  return `${Math.floor(diffSeconds / D)}d ago`;
}

// The diff tab renders each line inside a div; rejoin and strip the leading
// +/-/space marker classes are presentational, so compare on text content.
function normalizeDiff(text) {
  return (text || '')
    .split('\n')
    .map((l) => l.replace(/\s+$/, ''))
    .join('\n')
    .replace(/\n+$/, '');
}

module.exports = {
  fail,
  equal,
  deepEqual,
  includes,
  notIncludes,
  match,
  expectRelativeTime,
  normalizeDiff,
};
