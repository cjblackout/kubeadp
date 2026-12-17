export type TranscriptEntry =
  | { kind: 'text'; text: string; raw: string }
  | { kind: 'tool'; name: string; status?: string; input?: unknown; output?: string; raw: string }
  | { kind: 'step'; label: string; detail?: string; raw: string }
  | { kind: 'error'; message: string; raw: string }
  | { kind: 'plain'; text: string };

/**
 * Parses a single log/transcript line into one or more structured entries.
 * Recognizes OpenCode JSON events (step_start, step_finish, text, tool_use, error)
 * and Claude Code stream-json events (assistant, result, system).
 * Non-JSON lines are returned as plain entries.
 */
export function parseTranscriptLine(line: string): TranscriptEntry[] {
  const trimmed = line.trim();
  if (!trimmed) return [];
  if (!trimmed.startsWith('{') || !trimmed.endsWith('}')) {
    return [{ kind: 'plain', text: line }];
  }

  let obj: Record<string, unknown>;
  try {
    obj = JSON.parse(trimmed) as Record<string, unknown>;
  } catch {
    return [{ kind: 'plain', text: line }];
  }

  if (!obj || typeof obj !== 'object' || typeof obj.type !== 'string') {
    return [{ kind: 'plain', text: line }];
  }

  const part = (obj.part && typeof obj.part === 'object' ? obj.part : undefined) as
    | Record<string, unknown>
    | undefined;

  switch (obj.type) {
    case 'step_start':
    case 'step-start':
      return [{ kind: 'step', label: 'Step started', raw: line }];

    case 'step_finish':
    case 'step-finish': {
      const reason =
        typeof part?.reason === 'string'
          ? part.reason
          : typeof obj.reason === 'string'
            ? obj.reason
            : undefined;
      return [{ kind: 'step', label: 'Step finished', detail: reason, raw: line }];
    }

    case 'text': {
      const text =
        typeof part?.text === 'string'
          ? part.text
          : typeof obj.text === 'string'
            ? obj.text
            : '';
      if (!text) return [];
      return [{ kind: 'text', text, raw: line }];
    }

    case 'tool_use':
    case 'tool': {
      const state = (part?.state && typeof part.state === 'object' ? part.state : undefined) as
        | Record<string, unknown>
        | undefined;
      const name =
        typeof part?.tool === 'string'
          ? part.tool
          : typeof obj.name === 'string'
            ? obj.name
            : 'tool';
      const status = typeof state?.status === 'string' ? state.status : undefined;
      const input = state?.input ?? part?.input ?? obj.input;
      const output =
        typeof state?.output === 'string'
          ? state.output
          : typeof state?.error === 'string'
            ? state.error
            : undefined;
      return [{ kind: 'tool', name, status, input, output, raw: line }];
    }

    case 'assistant': {
      const message = obj.message as { content?: Array<Record<string, unknown>> } | undefined;
      const content = Array.isArray(message?.content) ? message.content : [];
      const entries: TranscriptEntry[] = [];
      for (const block of content) {
        if (!block || typeof block !== 'object') continue;
        if (block.type === 'text' && typeof block.text === 'string' && block.text) {
          entries.push({ kind: 'text', text: block.text, raw: line });
        } else if (block.type === 'tool_use') {
          entries.push({
            kind: 'tool',
            name: typeof block.name === 'string' ? block.name : 'tool',
            input: block.input,
            raw: line,
          });
        }
      }
      return entries.length > 0 ? entries : [{ kind: 'plain', text: line }];
    }

    case 'result': {
      const resultText = typeof obj.result === 'string' ? obj.result : '';
      const subtype = typeof obj.subtype === 'string' ? obj.subtype : undefined;
      const out: TranscriptEntry[] = [];
      if (resultText) out.push({ kind: 'text', text: resultText, raw: line });
      out.push({ kind: 'step', label: 'Completed', detail: subtype, raw: line });
      return out;
    }

    case 'system': {
      const subtype = typeof obj.subtype === 'string' ? obj.subtype : undefined;
      return [{ kind: 'step', label: 'System', detail: subtype, raw: line }];
    }

    case 'error': {
      const errObj = obj.error as Record<string, unknown> | undefined;
      const dataObj = errObj?.data as Record<string, unknown> | undefined;
      const msg =
        typeof dataObj?.message === 'string'
          ? dataObj.message
          : typeof errObj?.message === 'string'
            ? errObj.message
            : typeof obj.message === 'string'
              ? obj.message
              : trimmed;
      return [{ kind: 'error', message: msg, raw: line }];
    }

    default:
      return [{ kind: 'plain', text: line }];
  }
}

export function parseTranscriptLines(lines: string[]): {
  entries: TranscriptEntry[];
  hasStructuredEvents: boolean;
} {
  const entries: TranscriptEntry[] = [];
  let hasStructuredEvents = false;
  for (const line of lines) {
    const parsed = parseTranscriptLine(line);
    for (const entry of parsed) {
      if (entry.kind !== 'plain') hasStructuredEvents = true;
      entries.push(entry);
    }
  }
  return { entries, hasStructuredEvents };
}
