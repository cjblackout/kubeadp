import React, { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import api, { retryUnlessClientError } from '../api/client';
import { parseTranscriptLines } from '../utils/transcriptEvents';
import { TranscriptEntries } from './TranscriptEntries';

interface JobTranscriptViewerProps {
  namespace: string;
  name: string;
  isRunning: boolean;
}

export default function JobTranscriptViewer({ namespace, name, isRunning }: JobTranscriptViewerProps) {
  const [showRaw, setShowRaw] = useState(false);

  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['jobTranscript', namespace, name],
    queryFn: () => api.getJobLog(namespace, name),
    retry: retryUnlessClientError,
    refetchInterval: isRunning ? 3000 : false,
  });

  const lines = useMemo(() => (data?.log ? data.log.split('\n') : []), [data?.log]);
  const { entries, hasStructuredEvents } = useMemo(() => parseTranscriptLines(lines), [lines]);
  const renderFormatted = hasStructuredEvents && !showRaw;

  return (
    <div data-testid="job-transcript-viewer" className="always-dark rounded-xl border border-stone-800 bg-stone-900 text-stone-100 overflow-hidden">
      <div className="px-4 py-2 bg-stone-950 border-b border-stone-800 flex items-center justify-between text-xs text-stone-400">
        <span className="font-semibold uppercase tracking-wider">Engine Transcript</span>
        <div className="flex items-center gap-3">
          {hasStructuredEvents && (
            <button
              type="button"
              onClick={() => setShowRaw((v) => !v)}
              aria-pressed={showRaw}
              className={`px-2 py-0.5 rounded text-[11px] font-medium border transition-colors ${
                showRaw
                  ? 'bg-stone-800 text-stone-100 border-stone-600'
                  : 'bg-transparent text-stone-400 border-stone-700 hover:text-stone-200'
              }`}
            >
              {showRaw ? 'Formatted' : 'Raw'}
            </button>
          )}
          <span>{lines.length} {lines.length === 1 ? 'line' : 'lines'}</span>
        </div>
      </div>
      <div className="p-4 max-h-[560px] overflow-y-auto font-mono text-xs leading-relaxed">
        {isLoading && <div className="text-stone-400">Loading transcript...</div>}
        {!!error && (
          <div className="text-red-400">
            {(error as Error).message}{' '}
            <button onClick={() => refetch()} className="underline">Retry</button>
          </div>
        )}
        {!isLoading && !error && lines.length === 0 && (
          <div className="text-stone-500">No transcript output yet.</div>
        )}
        {!isLoading && !error && lines.length > 0 && (
          renderFormatted ? (
            <TranscriptEntries entries={entries} />
          ) : (
            lines.map((line, i) => (
              <div key={i} className="whitespace-pre-wrap break-words py-0.5 text-stone-200">
                {line}
              </div>
            ))
          )
        )}
      </div>
    </div>
  );
}
