import React from 'react';
import { Link } from 'react-router-dom';
import type { Job } from '../api/client';

const ORIGIN_SESSION = 'session';
const ORIGIN_EXTERNAL = 'external';

/**
 * OriginChip renders where a job came from, read from the adoption labels the
 * operator stamps on jobs started by orchestrator sessions:
 * kubeadp.io/origin (session|external) plus kubeadp.io/origin-session. A job
 * with no origin label was submitted directly, so it is shown as "direct".
 */
export default function OriginChip({ job }: { job: Job }) {
  const labels = job.labels || {};
  const origin = labels['kubeadp.io/origin'];
  const originSession = labels['kubeadp.io/origin-session'];

  if (origin !== ORIGIN_SESSION && origin !== ORIGIN_EXTERNAL) {
    return (
      <span className="px-1.5 py-0.5 rounded text-[10px] font-mono font-medium bg-stone-100 text-stone-500">
        direct
      </span>
    );
  }

  const link =
    originSession && job.namespace
      ? `/sessions/${job.namespace}/${originSession}`
      : null;

  const cls =
    origin === ORIGIN_SESSION
      ? 'bg-indigo-50 text-indigo-700 border-indigo-200 hover:border-indigo-300'
      : 'bg-amber-50 text-amber-700 border-amber-200 hover:border-amber-300';

  const title = originSession ? `Started by session ${originSession}` : `Origin: ${origin}`;

  const chip = (
    <span
      className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-mono font-medium border ${cls}`}
      title={title}
    >
      {origin}
      {originSession && <span className="opacity-70">{originSession}</span>}
    </span>
  );

  if (link) {
    return (
      <Link to={link} className="focus:outline-none focus:ring-2 focus:ring-primary-500 rounded">
        {chip}
      </Link>
    );
  }
  return chip;
}
