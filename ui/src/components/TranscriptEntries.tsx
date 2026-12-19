import React from 'react';
import { TranscriptEntry } from '../utils/transcriptEvents';

interface TranscriptEntriesProps {
  entries: TranscriptEntry[];
}

export function TranscriptEntries({ entries }: TranscriptEntriesProps) {
  return (
    <div className="space-y-2.5">
      {entries.map((entry, idx) => {
        if (entry.kind === 'step') {
          return (
            <div
              key={idx}
              className="flex items-center gap-2 py-1 text-[11px] uppercase tracking-wider text-stone-500"
            >
              <span className="h-px flex-1 bg-stone-800" />
              <span>
                {entry.label}
                {entry.detail ? ` (${entry.detail})` : ''}
              </span>
              <span className="h-px flex-1 bg-stone-800" />
            </div>
          );
        }

        if (entry.kind === 'text') {
          return (
            <div
              key={idx}
              className="whitespace-pre-wrap break-words font-sans text-sm leading-relaxed text-stone-100"
            >
              {entry.text}
            </div>
          );
        }

        if (entry.kind === 'tool') {
          const inputText =
            entry.input !== undefined
              ? typeof entry.input === 'string'
                ? entry.input
                : JSON.stringify(entry.input, null, 2)
              : undefined;
          return (
            <details
              key={idx}
              className="rounded-lg border border-stone-800 bg-stone-950/70 text-xs"
            >
              <summary className="cursor-pointer select-none px-3 py-1.5 flex items-center gap-2 text-stone-300 hover:text-stone-100">
                <span className="font-mono font-semibold text-primary-400">{entry.name}</span>
                {entry.status && (
                  <span className="px-1.5 py-0.5 rounded bg-stone-800 text-[10px] text-stone-400">
                    {entry.status}
                  </span>
                )}
              </summary>
              <div className="px-3 pb-2.5 pt-1 border-t border-stone-800 space-y-2 font-mono text-[11px]">
                {inputText && (
                  <div>
                    <div className="text-stone-500 uppercase text-[10px] mb-0.5">Input</div>
                    <pre className="whitespace-pre-wrap break-words text-stone-300 bg-stone-900 rounded p-2 overflow-x-auto">
                      {inputText}
                    </pre>
                  </div>
                )}
                {entry.output && (
                  <div>
                    <div className="text-stone-500 uppercase text-[10px] mb-0.5">Output</div>
                    <pre className="whitespace-pre-wrap break-words text-stone-300 bg-stone-900 rounded p-2 overflow-x-auto max-h-64 overflow-y-auto">
                      {entry.output}
                    </pre>
                  </div>
                )}
              </div>
            </details>
          );
        }

        if (entry.kind === 'error') {
          return (
            <div
              key={idx}
              role="alert"
              className="rounded-lg border border-red-900/60 bg-red-950/40 px-3 py-2 text-xs text-red-300 whitespace-pre-wrap break-words"
            >
              {entry.message}
            </div>
          );
        }

        return (
          <div key={idx} className="whitespace-pre-wrap break-words font-mono text-xs text-stone-300 py-0.5">
            {entry.text}
          </div>
        );
      })}
    </div>
  );
}
