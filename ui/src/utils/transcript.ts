import type { LogEntry } from '../api/client';

/**
 * Joins entries of the same step: streamed pieces of a text become one text,
 * and the result of a tool takes the place of its call. Returns a new list;
 * the entries already joined stay as they are.
 */
export function joinSteps(joined: LogEntry[], next: LogEntry[]): LogEntry[] {
  const out = [...joined];
  const positions = new Map(out.map((entry, i) => [entry.step, i]));
  for (const entry of next) {
    // Lifecycle and usage events carry nothing to read.
    if (entry.kind === 'status') continue;
    const at = entry.step === undefined ? undefined : positions.get(entry.step);
    const before = at === undefined ? undefined : out[at];
    if (at !== undefined && before?.kind === entry.kind && entry.kind === 'assistant') {
      out[at] = { ...before, text: before.text + entry.text };
    } else if (at !== undefined && before?.kind === 'tool_call' && entry.kind === 'tool_result') {
      out[at] = { ...before, ...entry, input: entry.input ?? before.input, tool: entry.tool ?? before.tool };
    } else {
      if (entry.step !== undefined) positions.set(entry.step, out.length);
      out.push(entry);
    }
  }
  return out;
}
