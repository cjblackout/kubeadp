import React from 'react';
import { getJobStatusStyle } from '../utils/jobStatus';

interface StatusBadgeProps {
  phase: string;
}

function StatusBadge({ phase }: StatusBadgeProps) {
  const lowerPhase = phase.toLowerCase();

  const style = getJobStatusStyle(phase);
  const isActive = lowerPhase === 'running' || lowerPhase === 'queued' || lowerPhase === 'compacting';

  return (
    <span
      className={`inline-flex items-center text-xs font-medium ${style.text}`}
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
