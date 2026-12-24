import React, { useEffect, useRef, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import api, { retryUnlessClientError, type LogEntry } from '../api/client';
import { joinSteps } from '../utils/transcript';
import { TranscriptEntries } from './TranscriptEntries';

interface JobTranscriptViewerProps {
  namespace: string;
  name: string;
  isRunning: boolean;
}

export default function JobTranscriptViewer({ namespace, name, isRunning }: JobTranscriptViewerProps) {
  const [showRaw, setShowRaw] = useState(false);
  const queryClient = useQueryClient();

  // Reads only what is new since the last request.
  const queryKey = ['jobTranscript', namespace, name];
  const transcript = useQuery({
    queryKey,
    queryFn: async () => {
      const read = queryClient.getQueryData<{ entries: LogEntry[]; offset: number }>(queryKey);
      let entries = read?.entries ?? [];
      let offset = read?.offset;
      for (;;) {
        const page = await api.getJobTranscript(namespace, name, offset);
        entries = joinSteps(entries, page.entries ?? []);
        const done = !page.has_more || page.next_offset <= (offset ?? 0);
        offset = page.next_offset;
        if (done) return { entries, offset };
      }
    },
    retry: retryUnlessClientError,
    refetchInterval: isRunning ? 3000 : false,
  });
  const raw = useQuery({
    queryKey: ['jobTranscriptRaw', namespace, name],
    queryFn: async () => {
      let log = '';
      let offset = 0;
      for (;;) {
        const page = await api.getJobLog(namespace, name, offset);
        log += page.log;
        if (!page.has_more || page.next_offset <= offset) return { log };
        offset = page.next_offset;
      }
    },
    enabled: showRaw,
    retry: retryUnlessClientError,
  });

  // The last lines are written after the last read while the job still ran.
  const { refetch } = transcript;
  const wasRunning = useRef(isRunning);
  useEffect(() => {
    if (wasRunning.current && !isRunning) void refetch();
    wasRunning.current = isRunning;
  }, [isRunning, refetch]);

  const shown = showRaw ? raw : transcript;
  const entries = transcript.data?.entries ?? [];
  const label = showRaw ? 'Show Formatted' : 'Show Raw';

  return (
    <div data-testid="job-transcript-viewer" className="always-dark rounded-xl border border-stone-800 bg-stone-900 text-stone-100 overflow-hidden">
      <div className="px-4 py-2 bg-stone-950 border-b border-stone-800 flex items-center justify-between text-xs text-stone-400">
        <h3 className="font-semibold">Transcript</h3>
        <button
          type="button"
          onClick={() => setShowRaw((v) => !v)}
          aria-pressed={showRaw}
          aria-label={label}
          title={label}
          className={`inline-flex items-center justify-center rounded p-1.5 transition-colors ${
            showRaw ? 'bg-stone-800 text-stone-100' : 'text-stone-400 hover:text-stone-100'
          }`}
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="m16 18 6-6-6-6" />
            <path d="m8 6-6 6 6 6" />
          </svg>
        </button>
      </div>
      <div className="p-4 max-h-[560px] overflow-y-auto">
        {shown.isLoading && <div className="text-xs text-stone-400">Loading transcript...</div>}
        {!!shown.error && (
          <div className="text-xs text-red-300">
            {(shown.error as Error).message}{' '}
            <button type="button" onClick={() => shown.refetch()} className="underline">Retry</button>
          </div>
        )}
        {showRaw && raw.data && (
          <pre className="font-mono text-xs whitespace-pre-wrap break-words text-stone-200">{raw.data.log}</pre>
        )}
        {!showRaw && transcript.data && (
          entries.length > 0 ? (
            <TranscriptEntries entries={entries} />
          ) : (
            <div className="text-xs text-stone-400">
              {isRunning ? 'Nothing written yet.' : 'This job wrote no transcript.'}
            </div>
          )
        )}
      </div>
    </div>
  );
}
