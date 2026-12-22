import React, { useId, useState } from 'react';
import { Link } from 'react-router-dom';
import type { Job } from '../api/client';

const ORIGIN_SESSION = 'session';
const ORIGIN_EXTERNAL = 'external';

/**
 * OriginChip renders where a job came from, read from the adoption labels the
 * operator stamps on jobs found on a worker Agent:
 * kubeadp.io/origin (session|external) plus kubeadp.io/origin-session.
 *
 * - no origin label            -> "Submitted": the job was submitted as a kubeadp Job
 * - origin session             -> "Started by session <name>": an orchestrator session
 *                                 started the job on the worker; the name links to the
 *                                 session
 * - origin external            -> "Found on agent": started directly on the worker by
 *                                 something else; the operator's adoption found it and
 *                                 created the Job
 *
 * A tooltip on each chip explains the meaning in one sentence; it is visible on
 * hover and while the chip (or the session link) has keyboard focus. Chips that
 * are not links are focusable so the tooltip can be reached by keyboard.
 */
export default function OriginChip({ job }: { job: Job }) {
  const labels = job.labels || {};
  const origin = labels['kubeadp.io/origin'];
  const originSession = labels['kubeadp.io/origin-session'];
  const tooltipId = useId();
  const [visible, setVisible] = useState(false);

  const isSession = origin === ORIGIN_SESSION;
  const isExternal = origin === ORIGIN_EXTERNAL;
  const hasLabel = isSession || isExternal;

  const link =
    hasLabel && originSession && job.namespace && job.agentRef?.name
      ? `/agents/${job.namespace}/${job.agentRef.name}?session=${originSession}`
      : null;

  const cls = !hasLabel
    ? 'bg-stone-100 text-stone-500'
    : isSession
      ? 'bg-indigo-50 text-indigo-700 border border-indigo-200 hover:border-indigo-300'
      : 'bg-amber-50 text-amber-700 border border-amber-200 hover:border-amber-300';

  const label = !hasLabel
    ? 'Submitted'
    : isSession
      ? originSession
        ? `Started by session ${originSession}`
        : 'Started by a session'
      : 'Found on agent';
  const tooltip = !hasLabel
    ? 'Submitted as a kubeadp Job by a user or by the controller.'
    : isSession
      ? 'An orchestrator session started this job on the agent.'
      : 'Started directly on the agent by something else; the operator found it and adopted it.';

  const chip = (
    <span
      tabIndex={link ? undefined : 0}
      className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-mono font-medium focus:outline-none focus:ring-2 focus:ring-primary-500 ${cls}`}
    >
      {label}
    </span>
  );

  return (
    <span
      className="relative inline-flex"
      aria-describedby={tooltipId}
      onMouseEnter={() => setVisible(true)}
      onMouseLeave={() => setVisible(false)}
      onFocus={() => setVisible(true)}
      onBlur={() => setVisible(false)}
    >
      {link ? (
        <Link to={link} className="focus:outline-none focus:ring-2 focus:ring-primary-500 rounded">
          {chip}
        </Link>
      ) : (
        chip
      )}
      <span
        id={tooltipId}
        role="tooltip"
        className={`pointer-events-none absolute bottom-full left-1/2 z-20 mb-1 w-max max-w-xs -translate-x-1/2 whitespace-normal rounded-md border border-stone-200 bg-white px-2 py-1 text-[11px] font-normal leading-snug text-stone-600 shadow-sm transition-opacity duration-100 dark:border-stone-700 dark:bg-stone-900 dark:text-stone-300 ${
          visible ? 'opacity-100' : 'opacity-0'
        }`}
      >
        {tooltip}
      </span>
    </span>
  );
}
