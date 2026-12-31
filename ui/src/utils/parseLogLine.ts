import type { AgentSession, Job } from '../api/client';
import type { LogLine } from './logTypes';

// Keys consumed by the fixed columns (time, level, source, object, message) and
// the structural reconcile fields; everything else is shown as a key=value tail.
const RESERVED_KEYS = new Set([
  'ts',
  'timestamp',
  'time',
  'level',
  'logger',
  'component',
  'controller',
  'controllerGroup',
  'controllerKind',
  'object',
  'namespace',
  'name',
  'msg',
  'message',
  'job',
  'job_id',
  'session',
  'session_name',
]);

// Ordinal of each normalised level, used by the minimum-level filter.
export const LEVEL_ORDER: Record<string, number> = {
  debug: 0,
  info: 1,
  warn: 2,
  error: 3,
};

function numericLevel(n: number): string {
  if (n <= -1) return 'debug';
  if (n === 0) return 'info';
  if (n === 1) return 'warn';
  return 'error';
}

/**
 * Normalise a raw level onto debug/info/warn/error. Handles zap named levels,
 * the "Level(N)" form zap uses for verbosity levels outside the named set
 * (Level(-2) and lower are debug), and plain numbers.
 */
export function normalizeLevel(level: unknown): string {
  if (typeof level === 'number' && Number.isFinite(level)) return numericLevel(level);
  if (typeof level === 'string') {
    const s = level.trim().toLowerCase();
    if (!s) return 'info';
    const m = /^level\((-?\d+)\)$/.exec(s);
    if (m) return numericLevel(parseInt(m[1], 10));
    if (s === 'debug') return 'debug';
    if (s === 'info') return 'info';
    if (s === 'warn' || s === 'warning') return 'warn';
    if (s === 'error' || s === 'err' || s === 'dpanic' || s === 'panic' || s === 'fatal' || s === 'critical')
      return 'error';
  }
  return 'info';
}

function str(v: unknown): string | undefined {
  return typeof v === 'string' && v ? v : undefined;
}

// Resolve the object of a structured line: the explicit "object" field (an
// event line's object, a string or an ObjectReference), the key named after
// the controllerKind (a reconcile line's target), namespace/name, or the job
// or session the daemon names.
function resolveObject(rec: Record<string, unknown>): string | undefined {
  const o = rec.object;
  if (typeof o === 'string' && o) return o;
  if (o && typeof o === 'object' && !Array.isArray(o)) {
    const ref = o as Record<string, unknown>;
    const ns = str(ref.namespace) ?? '';
    const nm = str(ref.name) ?? '';
    if (ns && nm) return `${ns}/${nm}`;
    if (nm) return nm;
  }
  const kind = str(rec.controllerKind);
  if (kind && kind in rec) {
    const v = rec[kind];
    if (typeof v === 'string' && v) return v;
  }
  const ns = str(rec.namespace);
  const nm = str(rec.name);
  if (ns && nm) return `${ns}/${nm}`;
  if (nm) return nm;
  return str(rec.job) ?? str(rec.job_id) ?? str(rec.session) ?? str(rec.session_name);
}

/**
 * Parse one structured log line for the log screen. JSON lines emitted by the
 * controller, server (zap), and agent daemon (tracing) map onto Time, Level,
 * Source, Object, Message; the remaining fields are kept for the key=value
 * tail. Non-JSON lines (stack traces, init-container output) are kept readable
 * as plain text with level info.
 */
export function parseLogLine(line: string, id: string | number): LogLine {
  const raw = line.replace(/\r$/, '');
  try {
    const obj = JSON.parse(raw);
    if (obj && typeof obj === 'object' && !Array.isArray(obj)) {
      const rec = obj as Record<string, unknown>;
      const time = rec.ts ?? rec.timestamp ?? rec.time;
      const component =
        str(rec.component) ?? str(rec.logger) ?? str(rec.controller) ?? undefined;
      const text = rec.msg ?? rec.message ?? '';
      const kind = str(rec.controllerKind);
      const fields: Record<string, unknown> = {};
      for (const [k, v] of Object.entries(rec)) {
        // Drop the fixed-column keys and the reconcile target key (the object
        // is already shown in its own column).
        if (RESERVED_KEYS.has(k)) continue;
        if (kind && k === kind) continue;
        fields[k] = v;
      }
      return {
        id: String(id),
        time: time !== undefined && time !== null ? String(time) : undefined,
        level: normalizeLevel(rec.level),
        component,
        object: resolveObject(rec),
        text: String(text),
        fields: Object.keys(fields).length > 0 ? fields : undefined,
      };
    }
  } catch {
    // Not JSON — fall through to plain text.
  }
  return { id: String(id), level: 'info', text: raw };
}

/** Whether the line is a structured (JSON object) log entry. */
export function isStructuredLogLine(line: string): boolean {
  const s = line.trim();
  if (!s.startsWith('{')) return false;
  try {
    const v = JSON.parse(s);
    return v !== null && typeof v === 'object' && !Array.isArray(v);
  } catch {
    return false;
  }
}

function timeMs(line: LogLine): number {
  if (!line.time) return NaN;
  const ms = Date.parse(line.time);
  return ms;
}

/**
 * Compare two lines for the log's time order. Lines without a time (and
 * without a time inherited from the line before them) stay at the front, in
 * arrival order; the rest sort by time, ties in arrival order. The comparison
 * is stable only for the caller: sortLogLines sorts in place.
 */
export function compareLogLines(a: LogLine, b: LogLine): number {
  const ta = timeMs(a);
  const tb = timeMs(b);
  if (Number.isNaN(ta) && Number.isNaN(tb)) {
    return Number(a.id) - Number(b.id);
  }
  if (Number.isNaN(ta)) return -1;
  if (Number.isNaN(tb)) return 1;
  if (ta !== tb) return ta - tb;
  return Number(a.id) - Number(b.id);
}

/** Sort lines into the log's time order, in place. */
export function sortLogLines(lines: LogLine[]): LogLine[] {
  return lines.sort(compareLogLines);
}

/** Jobs by the id the agent gives them; its log names jobs by this id. */
export function jobsById(jobs: Job[]): Map<string, Job> {
  return new Map(jobs.filter((j) => j.jobId).map((j) => [j.jobId as string, j]));
}

/**
 * Link a line of an agent log to the Job or session it is about. A run without
 * an object in the cluster keeps its id as plain text.
 */
export function linkRun(line: LogLine, jobs: Map<string, Job>, sessions: AgentSession[]): LogLine {
  if (!line.object) return line;
  const job = jobs.get(line.object);
  if (job) return { ...line, job: { namespace: job.namespace, name: job.name, displayName: job.displayName } };
  const session = sessions.find((s) => s.name === line.object);
  if (!session) return line;
  return {
    ...line,
    session: {
      namespace: session.namespace,
      name: session.name,
      displayName: session.displayName,
      agentRef: session.agentName,
    },
  };
}
