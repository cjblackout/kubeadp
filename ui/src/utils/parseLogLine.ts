import type { LogLine } from '../components/LogTable';

const RESERVED_KEYS = new Set([
  'ts',
  'timestamp',
  'time',
  'level',
  'logger',
  'msg',
  'message',
  'namespace',
  'name',
]);

function normalizeLevel(level: unknown): string {
  if (typeof level === 'string' && level.trim()) return level.trim().toLowerCase();
  return 'info';
}

/**
 * Parse one control-plane log line into a table row. Structured JSON lines
 * (the controller and server emit zap JSON) map onto Time/Level/Component/
 * Object/Text; anything else is shown as plain text.
 */
export function parseLogLine(line: string, id: string | number): LogLine {
  const raw = line.replace(/\r$/, '');
  try {
    const obj = JSON.parse(raw);
    if (obj && typeof obj === 'object' && !Array.isArray(obj)) {
      const rec = obj as Record<string, unknown>;
      const time = rec.ts ?? rec.timestamp ?? rec.time;
      const namespace = typeof rec.namespace === 'string' ? rec.namespace : undefined;
      const name = typeof rec.name === 'string' ? rec.name : undefined;
      const object = namespace && name ? `${namespace}/${name}` : undefined;
      const text = rec.msg ?? rec.message ?? '';
      const fields: Record<string, unknown> = {};
      for (const [k, v] of Object.entries(rec)) {
        if (!RESERVED_KEYS.has(k)) fields[k] = v;
      }
      return {
        id: String(id),
        time: time !== undefined && time !== null ? String(time) : undefined,
        level: normalizeLevel(rec.level),
        component: typeof rec.logger === 'string' ? rec.logger : undefined,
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
