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
