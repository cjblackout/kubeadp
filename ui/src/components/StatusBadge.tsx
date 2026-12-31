import React from 'react';
import { getJobStatusStyle } from '../utils/jobStatus';

/** The state whose colours a state outside the job lifecycle takes. */
const TONES = { ok: 'completed', warn: 'queued', error: 'failed', neutral: 'stopped' } as const;

interface StatusBadgeProps {
  phase: string;
  tone?: keyof typeof TONES;
}

/** The one display of a state in lists and page headings. */
function StatusBadge({ phase, tone }: StatusBadgeProps) {
  const lowerPhase = phase.toLowerCase();

  const style = getJobStatusStyle(tone ? TONES[tone] : lowerPhase === 'restarting' ? 'queued' : phase);
  const isActive = lowerPhase === 'running' || lowerPhase === 'queued' || lowerPhase === 'compacting' || lowerPhase === 'restarting';

  return (
    <span
      className={`inline-flex items-center whitespace-nowrap text-xs font-medium ${style.text}`}
    >
      {isActive ? (
        <span className="relative mr-1.5 flex h-1.5 w-1.5">
          <span className={`animate-ping absolute inline-flex h-full w-full rounded-full opacity-75 ${style.dot}`} />
          <span className={`relative inline-flex rounded-full h-1.5 w-1.5 ${style.dot}`} />
        </span>
      ) : (
        <span className={`mr-1.5 inline-flex rounded-full h-1.5 w-1.5 ${style.dot}`} />
      )}
      {phase}
    </span>
  );
}

export default StatusBadge;
