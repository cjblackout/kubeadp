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

// A raw log read is capped at this many bytes per request.
export const RAW_PORTION_BYTES = 256 * 1024;
// Offsets past the end are clamped by the worker, so a probe this far in
// reports the total log length in next_offset.
const TOTAL_PROBE_OFFSET = 2 ** 32;

export default function JobTranscriptViewer({ namespace, name, isRunning }: JobTranscriptViewerProps) {
  const [showRaw, setShowRaw] = useState(false);
  const queryClient = useQueryClient();

  // Reads only what is new since the last request, capped per read.
  const queryKey = ['jobTranscript', namespace, name];
  const transcript = useQuery({
    queryKey,
    queryFn: async () => {
      const read = queryClient.getQueryData<{ entries: LogEntry[]; offset: number }>(queryKey);
      let entries = read?.entries ?? [];
      let offset = read?.offset;
      let next = offset;
      // Follow the tail in capped reads until the server reports no more.
      for (let i = 0; i < 100; i++) {
        const page = await api.getJobTranscript(namespace, name, offset, RAW_PORTION_BYTES);
        entries = joinSteps(entries, page.entries ?? []);
        next = page.next_offset;
        if (page.has_more !== true || !(page.entries ?? []).length) break;
        offset = next;
      }
      return { entries, offset: next };
    },
    retry: retryUnlessClientError,
    refetchInterval: isRunning ? 3000 : false,
  });
  // Never pulls the whole log at once: the latest portion is loaded first and
  // "Load Previous" fetches the one before it, until the beginning is reached.
  const raw = useQuery({
    queryKey: ['jobTranscriptRaw', namespace, name],
    queryFn: async () => {
      const probe = await api.getJobLog(namespace, name, TOTAL_PROBE_OFFSET);
      const total = probe.next_offset;
      if (total <= RAW_PORTION_BYTES) {
        const whole = total === 0 ? probe : await api.getJobLog(namespace, name, 0);
        return { text: whole.log, start: 0 };
      }
      const start = total - RAW_PORTION_BYTES;
      const tail = await api.getJobLog(namespace, name, start, RAW_PORTION_BYTES);
      return { text: tail.log, start };
    },
    enabled: showRaw,
    retry: retryUnlessClientError,
  });

  // Everything loaded before the tail portion, newest window last.
  const [earlierText, setEarlierText] = useState('');
  const [loadedStart, setLoadedStart] = useState(0);
  const [loadingEarlier, setLoadingEarlier] = useState(false);
  const [earlierError, setEarlierError] = useState<string | null>(null);
  useEffect(() => {
    setEarlierText('');
    setLoadedStart(raw.data?.start ?? 0);
    setLoadingEarlier(false);
    setEarlierError(null);
  }, [raw.data, showRaw]);

  const loadEarlier = async () => {
    const data = raw.data;
    if (!data || loadingEarlier || loadedStart <= 0) return;
    const start = Math.max(0, loadedStart - RAW_PORTION_BYTES);
    const cut = loadedStart - start;
    setLoadingEarlier(true);
    setEarlierError(null);
    try {
      const page = await api.getJobLog(namespace, name, start, cut);
      // A server without limit support answers with everything from `start`;
      // keep only the bytes that belong to the requested window.
      const bytes = new TextEncoder().encode(page.log);
      const windowLog = new TextDecoder('utf-8').decode(bytes.subarray(0, cut));
      setEarlierText((t) => windowLog + t);
      setLoadedStart(start);
    } catch (err) {
      setEarlierError(err instanceof Error ? err.message : 'The previous entries could not be loaded.');
    } finally {
      setLoadingEarlier(false);
    }
  };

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
          <>
            {loadedStart > 0 && (
              <div className="mb-2 flex items-center justify-center gap-3 text-xs">
                <button
                  type="button"
                  onClick={() => void loadEarlier()}
                  disabled={loadingEarlier}
                  className="rounded border border-stone-700 px-2 py-1 text-stone-300 hover:bg-stone-800 disabled:opacity-50"
                >
                  {loadingEarlier ? 'Loading Previous' : 'Load Previous'}
                </button>
                {earlierError && <span className="text-red-300">{earlierError}</span>}
              </div>
            )}
            <pre className="font-mono text-xs whitespace-pre-wrap break-words text-stone-200">
              {earlierText + raw.data.text || (isRunning ? 'No output available.' : 'This job has no log output.')}
            </pre>
          </>
        )}
        {!showRaw && transcript.data && (
          entries.length > 0 ? (
            <TranscriptEntries entries={entries} />
          ) : (
            <div className="text-xs text-stone-400">
              {isRunning ? 'No output available.' : 'This job has no transcript.'}
            </div>
          )
        )}
      </div>
    </div>
  );
}
