import React from 'react';
import type { LogEntry } from '../api/client';
import { Markdown } from './Markdown';

/** The argument that says best what a tool call does: its first short text. */
function toolSummary(input: unknown): string | undefined {
  if (typeof input === 'string') return input;
  if (!input || typeof input !== 'object') return undefined;
  return Object.values(input).find((value): value is string => typeof value === 'string');
}

function Block({ title, children }: { title: string; children: string }) {
  return (
    <div>
      <div className="text-stone-400 mb-0.5">{title}</div>
      <pre className="whitespace-pre-wrap break-words text-stone-300 bg-stone-900 rounded p-2 max-h-64 overflow-auto">
        {children}
      </pre>
    </div>
  );
}

function Tool({ entry }: { entry: LogEntry }) {
  const running = entry.kind === 'tool_call';
  const failed = entry.level === 'error';
  const input =
    entry.input === undefined || typeof entry.input === 'string'
      ? entry.input
      : JSON.stringify(entry.input, null, 2);
  return (
    <details className="rounded-lg border border-stone-800 bg-stone-950/70 text-xs">
      <summary className="cursor-pointer select-none px-3 py-1.5 flex items-center gap-2 text-stone-300 hover:text-stone-100 min-w-0">
        <span className="font-mono font-semibold text-primary-400 shrink-0">{entry.tool || 'Tool'}</span>
        <span className="font-mono text-stone-400 truncate">{toolSummary(entry.input)}</span>
        {(running || failed) && (
          <span className={`ml-auto shrink-0 ${failed ? 'text-red-300' : 'text-stone-400'}`}>
            {failed ? 'Failed' : 'Running'}
          </span>
        )}
      </summary>
      <div className="px-3 pb-2.5 pt-1 border-t border-stone-800 space-y-2 font-mono text-[11px]">
        {input ? <Block title="Input">{input}</Block> : null}
        {!running && entry.text ? <Block title="Output">{entry.text}</Block> : null}
      </div>
    </details>
  );
}

function Folded({ title, text }: { title: string; text: string }) {
  return (
    <details className="rounded-lg border border-stone-800 bg-stone-950/40 text-xs">
      <summary className="cursor-pointer select-none px-3 py-1.5 text-stone-400 hover:text-stone-200">{title}</summary>
      <div className="px-3 pb-2.5 pt-1 border-t border-stone-800 leading-relaxed text-stone-300 whitespace-pre-wrap break-words">
        {text}
      </div>
    </details>
  );
}

/** One engine session, readable: texts as markdown, tools and thoughts folded. */
export function TranscriptEntries({ entries }: { entries: LogEntry[] }) {
  return (
    <div className="space-y-2">
      {entries.map((entry, idx) => {
        switch (entry.kind) {
          case 'tool_call':
          case 'tool_result':
            return <Tool key={idx} entry={entry} />;
          case 'reasoning':
            return <Folded key={idx} title="Thinking" text={entry.text} />;
          case 'prompt':
            return <Folded key={idx} title="Message to the Agent" text={entry.text} />;
          case 'final':
            // Shown in the report below the transcript.
            return null;
          default:
            return (
              <Markdown key={idx} className="text-sm leading-relaxed text-stone-100">
                {entry.text}
              </Markdown>
            );
        }
      })}
    </div>
  );
}
