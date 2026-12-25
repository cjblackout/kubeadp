import React from 'react';
import { Link } from 'react-router-dom';
import { EngineLabel } from './EngineLabel';
import { DisplayName } from './DisplayName';
import { formatDateTime } from '../utils/time';
import { toTitleCase } from '../lib/conditions';

export interface AgentJobRow {
  key: string;
  crName?: string;
  displayName?: string;
  agentName?: string;
  /** The session that started the job, and the agent that hosts this session. */
  startedBy?: { agent: string; name: string };
  localJobId?: string;
  status: string;
  engine?: string;
  startedAt?: string;
  completedAt?: string;
  duration?: string;
}

export interface AgentJobsTableProps {
  namespace: string;
  rows: AgentJobRow[];
  showAgentColumn?: boolean;
  emptyMessage?: string;
}

function formatDuration(startedAt?: string, completedAt?: string, fallback?: string): string {
  if (fallback) return fallback;
  if (!startedAt) return '-';
  const startMs = new Date(startedAt).getTime();
  const endMs = completedAt ? new Date(completedAt).getTime() : Date.now();
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs < startMs) return '-';
  const totalSecs = Math.floor((endMs - startMs) / 1000);
  if (totalSecs < 60) return `${totalSecs}s`;
  const mins = Math.floor(totalSecs / 60);
  const secs = totalSecs % 60;
  if (mins < 60) return `${mins}m ${secs}s`;
  const hrs = Math.floor(mins / 60);
  return `${hrs}h ${mins % 60}m`;
}

function statusBadgeClasses(status: string): string {
  const s = status.toLowerCase();
  if (s === 'running') return 'bg-blue-100 text-blue-700 dark:bg-blue-900/40 dark:text-blue-300';
  if (s === 'done' || s === 'completed') {
    return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/40 dark:text-emerald-300';
  }
  if (s === 'queued' || s === 'paused' || s === 'pending') {
    return 'bg-amber-100 text-amber-700 dark:bg-amber-900/40 dark:text-amber-300';
  }
  return 'bg-rose-100 text-rose-700 dark:bg-rose-900/40 dark:text-rose-300';
}

export default function AgentJobsTable({
  namespace,
  rows,
  showAgentColumn = false,
  emptyMessage = 'No jobs found on the agent storage.',
}: AgentJobsTableProps) {
  if (rows.length === 0) {
    return <p className="text-xs text-stone-400 font-mono">{emptyMessage}</p>;
  }

  return (
    <div className="border border-stone-200 rounded-lg overflow-x-auto bg-white dark:bg-transparent">
      <table className="min-w-full divide-y divide-stone-200 text-xs">
        <thead className="bg-stone-50">
          <tr>
            <th className="px-3 py-2 text-left font-display font-semibold text-stone-500">
              Job
            </th>
            {showAgentColumn && (
              <th className="px-3 py-2 text-left font-display font-semibold text-stone-500">
                Agent
              </th>
            )}
            <th className="px-3 py-2 text-left font-display font-semibold text-stone-500">
              Local Job ID
            </th>
            <th className="px-3 py-2 text-left font-display font-semibold text-stone-500">
              Status
            </th>
            <th className="px-3 py-2 text-left font-display font-semibold text-stone-500">
              Model / Engine
            </th>
            <th className="px-3 py-2 text-left font-display font-semibold text-stone-500">
              Started
            </th>
            <th className="px-3 py-2 text-left font-display font-semibold text-stone-500">
              Duration
            </th>
          </tr>
        </thead>
        <tbody className="divide-y divide-stone-100">
          {rows.map((row) => (
            <tr key={row.key} className="hover:bg-stone-50/60">
              <td className="px-3 py-2.5 whitespace-nowrap">
                {row.crName ? (
                  <div className="flex items-center gap-2">
                    <Link
                      to={`/jobs/${namespace}/${row.crName}`}
                      className="font-medium text-primary-600 hover:text-primary-700 hover:underline dark:text-primary-400"
                    >
                      <DisplayName name={row.crName} displayName={row.displayName} />
                    </Link>
                    {row.startedBy && (
                      <Link
                        to={`/agents/${namespace}/${row.startedBy.agent}?session=${row.startedBy.name}`}
                        title="Started by this session"
                        className="text-[10px] font-mono px-1.5 py-0.5 rounded bg-stone-100 text-stone-600 hover:text-primary-600"
                      >
                        {row.startedBy.name}
                      </Link>
                    )}
                  </div>
                ) : (
                  <span className="text-stone-400">Direct</span>
                )}
              </td>
              {showAgentColumn && (
                <td className="px-3 py-2.5 whitespace-nowrap">
                  {row.agentName ? (
                    <Link
                      to={`/agents/${namespace}/${row.agentName}`}
                      className="font-medium text-stone-700 hover:text-primary-600 dark:hover:text-primary-400 transition-colors"
                    >
                      {row.agentName}
                    </Link>
                  ) : (
                    <span className="text-stone-400">-</span>
                  )}
                </td>
              )}
              <td className="px-3 py-2.5 whitespace-nowrap font-mono text-stone-800">
                {row.localJobId || '-'}
              </td>
              <td className="px-3 py-2.5 whitespace-nowrap">
                <span className={`text-[10px] font-mono px-1.5 py-0.5 rounded font-semibold ${statusBadgeClasses(row.status)}`}>
                  {toTitleCase(row.status)}
                </span>
              </td>
              <td className="px-3 py-2.5 whitespace-nowrap font-mono text-stone-600">
                {row.engine ? <EngineLabel engine={row.engine} /> : '-'}
              </td>
              <td className="px-3 py-2.5 whitespace-nowrap font-mono text-stone-500">
                {row.startedAt ? formatDateTime(row.startedAt) : '-'}
              </td>
              <td className="px-3 py-2.5 whitespace-nowrap font-mono text-stone-500">
                {formatDuration(row.startedAt, row.completedAt, row.duration)}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
