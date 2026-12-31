import mergePatch from 'json-merge-patch';

/** The value of a text field, or nothing when it is blank. */
export const text = (value: string): string | undefined => value.trim() || undefined;

/** The value of a number field, or nothing when it is blank or not a number. */
export const number = (value: string): number | undefined => {
  const trimmed = value.trim();
  if (!trimmed) return undefined;
  const parsed = Number(trimmed);
  return Number.isFinite(parsed) ? parsed : undefined;
};

export const list = <T>(items: T[]): T[] | undefined => (items.length > 0 ? items : undefined);

/** The object, or nothing when none of its fields is set. */
export const filled = <T extends object>(value: T): T | undefined =>
  Object.values(value).some((v) => v !== undefined) ? value : undefined;

/**
 * The JSON merge patch that turns one form result into another. Only what the
 * user changed is in it, so fields the form does not show stay as they are.
 */
export function specPatch(before: object, after: object): Record<string, unknown> {
  const plain = (value: object) => JSON.parse(JSON.stringify(value));
  return (mergePatch.generate(plain(before), plain(after)) ?? {}) as Record<string, unknown>;
}

const words = (key: string) =>
  key.replace(/([a-z0-9])([A-Z])/g, '$1 $2').replace(/^./, (c) => c.toUpperCase());

function shown(value: unknown): string {
  if (value === undefined || value === null || value === '') return 'not set';
  if (value === true) return 'on';
  if (value === false) return 'off';
  if (Array.isArray(value)) return value.length === 1 ? '1 entry' : `${value.length} entries`;
  const line = String(value).replace(/\s+/g, ' ');
  return line.length > 60 ? `${line.slice(0, 59)}…` : line;
}

const isObject = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/** What `specPatch` changes, one readable line per field: "Time Zone: not set → Europe/Berlin". */
export function specChanges(before: object, after: object): string[] {
  const lines: string[] = [];
  const walk = (patch: Record<string, unknown>, old: unknown, path: string[]) => {
    for (const [key, next] of Object.entries(patch)) {
      const previous = isObject(old) ? old[key] : undefined;
      // The template of a cron job is the job itself, not a level of its own.
      const name = key === 'jobTemplate' || key === 'spec' ? path : [...path, words(key)];
      if (isObject(next)) walk(next, previous, name);
      else if (next === null && isObject(previous)) lines.push(`${name.join(' › ')}: removed`);
      else lines.push(`${name.join(' › ')}: ${shown(previous)} → ${shown(next)}`);
    }
  };
  walk(specPatch(before, after), before, []);
  return lines;
}

/** Why a text is not a JSON object; undefined when it is one or empty. */
export function jsonObjectError(value: string, label: string): string | undefined {
  if (!value.trim()) return undefined;
  try {
    const parsed: unknown = JSON.parse(value);
    return isObject(parsed) ? undefined : `${label} must be a JSON object.`;
  } catch {
    return `${label} must be valid JSON.`;
  }
}
