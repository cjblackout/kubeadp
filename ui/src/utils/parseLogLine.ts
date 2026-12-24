import type { AgentSession, Job } from '../api/client';
import type { LogLine } from '../components/LogTable';

const RESERVED_KEYS = new Set([
  'ts',
  'timestamp',
  'time',
  'level',
  'logger',
  'component',
  'msg',
  'message',
  'namespace',
  'name',
  'job',
  'job_id',
  'session',
  'session_name',
]);

function normalizeLevel(level: unknown): string {
  if (typeof level === 'string' && level.trim()) return level.trim().toLowerCase();
  return 'info';
}

/**
 * Parse one structured log line into a table row. JSON lines emitted by the
 * controller, server (zap), and agent daemon (tracing) map onto
 * Time/Level/Component/Object/Message; anything else is shown as plain text
 * with level info.
 */
export function parseLogLine(line: string, id: string | number): LogLine {
  const raw = line.replace(/\r$/, '');
  try {
    const obj = JSON.parse(raw);
    if (obj && typeof obj === 'object' && !Array.isArray(obj)) {
      const rec = obj as Record<string, unknown>;
      const time = rec.ts ?? rec.timestamp ?? rec.time;
      const recNs = typeof rec.namespace === 'string' ? rec.namespace : undefined;
      const name = typeof rec.name === 'string' ? rec.name : undefined;
      const jobId =
        typeof rec.job === 'string' && rec.job
          ? rec.job
          : typeof rec.job_id === 'string' && rec.job_id
            ? rec.job_id
            : undefined;
      const sessionId =
        typeof rec.session === 'string' && rec.session
          ? rec.session
          : typeof rec.session_name === 'string' && rec.session_name
            ? rec.session_name
            : undefined;
      const object =
        recNs && name
          ? `${recNs}/${name}`
          : jobId ?? sessionId ?? undefined;
      const component =
        typeof rec.component === 'string' && rec.component
          ? rec.component
          : typeof rec.logger === 'string' && rec.logger
            ? rec.logger
            : undefined;
      const text = rec.msg ?? rec.message ?? '';
      const fields: Record<string, unknown> = {};
      for (const [k, v] of Object.entries(rec)) {
        if (!RESERVED_KEYS.has(k)) fields[k] = v;
      }
      return {
        id: String(id),
        time: time !== undefined && time !== null ? String(time) : undefined,
        level: normalizeLevel(rec.level),
        component,
        object,
        text: String(text),
        fields: Object.keys(fields).length > 0 ? fields : undefined,
      };
    }
  } catch {
    // Not JSON — fall through to plain text.
  }
  return { id: String(id), level: 'info', text: raw };
}

/** Parse a block of raw log text (one line per entry) into table rows. */
export function parseLogText(text: string): LogLine[] {
  if (!text) return [];
  const lines = text.split('\n').filter((l) => l.length > 0);
  return lines.map((l, i) => parseLogLine(l, i));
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
