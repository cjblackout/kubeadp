import React, { useId, useState } from 'react';
import { Link } from 'react-router-dom';
import type { Job } from '../api/client';

const ORIGIN_SESSION = 'session';
const ORIGIN_EXTERNAL = 'external';

/**
 * OriginChip renders where a job came from, read from the origin labels the
 * operator stamps on a job started by a session or another job:
 * kubeadp.io/origin (session|external) plus kubeadp.io/origin-session.
 *
 * - no origin label            -> "Submitted": the job was submitted as a kubeadp Job
 * - origin session             -> "Started by session <name>": an orchestrator session
 *                                 started the job; the name links to the session
 * - origin external            -> "Started by another job": started by a Job
 *
 * A tooltip on each chip explains the meaning in one sentence; it is visible on
 * hover and while the chip (or the session link) has keyboard focus. Chips that
 * are not links are focusable so the tooltip can be reached by keyboard.
 */
export default function OriginChip({
  job,
  hideSubmitted = false,
}: {
  job: Job;
  /** Show the chip only for jobs with a special origin. */
  hideSubmitted?: boolean;
}) {
  const labels = job.labels || {};
  const origin = labels['kubeadp.io/origin'];
  const originSession = labels['kubeadp.io/origin-session'];
  const forkedFrom = labels['kubeadp.io/forked-from'];
  const reviewedFrom = labels['kubeadp.io/reviewed-from'];
  const tooltipId = useId();
  const [visible, setVisible] = useState(false);

  const isSession = origin === ORIGIN_SESSION;
  const isExternal = origin === ORIGIN_EXTERNAL;
  const isFork = Boolean(forkedFrom);
  const isReview = Boolean(reviewedFrom);
  const hasLabel = isSession || isExternal || isFork || isReview;

  if (hideSubmitted && !hasLabel) return null;

  const link =
    isReview && job.namespace
      ? `/jobs/${job.namespace}/${reviewedFrom}`
      : isFork && job.namespace
        ? `/jobs/${job.namespace}/${forkedFrom}`
        : (isSession || isExternal) && originSession && job.namespace && job.agentRef?.name
          ? `/agents/${job.namespace}/${job.agentRef.name}?session=${originSession}`
          : null;

  const cls = !hasLabel
    ? 'bg-stone-100 text-stone-500'
    : isReview
      ? 'bg-sky-50 text-sky-700 border border-sky-200 hover:border-sky-300'
      : isFork
        ? 'bg-emerald-50 text-emerald-700 border border-emerald-200 hover:border-emerald-300'
        : isSession
          ? 'bg-indigo-50 text-indigo-700 border border-indigo-200 hover:border-indigo-300'
          : 'bg-amber-50 text-amber-700 border border-amber-200 hover:border-amber-300';

  const label = !hasLabel
    ? 'Submitted'
    : isReview
      ? `Review of ${reviewedFrom}`
      : isFork
        ? `Fork of ${forkedFrom}`
        : isSession
          ? originSession
            ? `Started by session ${originSession}`
            : 'Started by a session'
          : 'Started by another job';
  const tooltip = !hasLabel
    ? 'Submitted as a kubeadp Job by a user or by the controller.'
    : isReview
      ? 'This read-only job reviews the diff of another job.'
      : isFork
        ? 'This job was forked from another job.'
        : isSession
          ? 'A session started this job on the agent.'
          : 'Another job started this job on the agent.';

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
        className={`pointer-events-none absolute bottom-full left-1/2 z-20 mb-1 w-max max-w-xs -translate-x-1/2 whitespace-normal rounded-md border border-stone-200 bg-white px-2 py-1 text-[11px] font-normal leading-snug text-stone-600 shadow-sm transition-opacity duration-100 ${
          visible ? 'opacity-100' : 'opacity-0'
        }`}
      >
        {tooltip}
      </span>
    </span>
  );
}
