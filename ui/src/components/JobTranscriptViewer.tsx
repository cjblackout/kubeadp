import React from 'react';
import { useQuery } from '@tanstack/react-query';
import api, { retryUnlessClientError } from '../api/client';

interface JobTranscriptViewerProps {
  namespace: string;
  name: string;
  isRunning: boolean;
}

export default function JobTranscriptViewer({ namespace, name, isRunning }: JobTranscriptViewerProps) {
  const { data, isLoading, error, refetch } = useQuery({
    queryKey: ['jobTranscript', namespace, name],
    queryFn: () => api.getJobLog(namespace, name),
    retry: retryUnlessClientError,
    refetchInterval: isRunning ? 3000 : false,
  });

  const lines = data?.log ? data.log.split('\n') : [];

  return (
    <div data-testid="job-transcript-viewer" className="always-dark rounded-xl border border-stone-800 bg-stone-900 text-stone-100 overflow-hidden">
      <div className="px-4 py-2 bg-stone-950 border-b border-stone-800 flex items-center justify-between text-xs text-stone-400">
        <span className="font-semibold uppercase tracking-wider">Engine Transcript</span>
        <span>{lines.length} {lines.length === 1 ? 'line' : 'lines'}</span>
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
        {lines.map((line, i) => (
          <div key={i} className="whitespace-pre-wrap break-words py-0.5 text-stone-200">
            {line}
          </div>
        ))}
      </div>
    </div>
  );
}
