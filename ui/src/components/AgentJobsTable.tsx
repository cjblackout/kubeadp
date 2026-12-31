import React from 'react';
import { Link } from 'react-router-dom';
import { formatSeconds } from '../utils/time';
import { EngineLabel } from './EngineLabel';
import { DisplayName } from './DisplayName';
import { formatDateTime } from '../utils/time';
import { runStatusLabel } from '../utils/jobStatus';
import StatusBadge from './StatusBadge';
import { ResourceTable, type ResourceColumn } from './ResourceTable';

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

function formatDuration(status: string, startedAt?: string, completedAt?: string, fallback?: string): string {
  if (fallback) return fallback;
  // Only a running job has a duration without an end.
  if (!startedAt || (!completedAt && status.toLowerCase() !== 'running')) return '—';
  const startMs = new Date(startedAt).getTime();
  const endMs = completedAt ? new Date(completedAt).getTime() : Date.now();
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || endMs < startMs) return '—';
  return formatSeconds((endMs - startMs) / 1000);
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

  const columns: ResourceColumn<AgentJobRow>[] = [
    {
      key: 'job',
      label: 'Job',
      mobileRole: 'name',
      render: (row) =>
        row.crName ? (
          <span className="inline-flex max-w-full items-center gap-2">
            <Link
              to={`/jobs/${namespace}/${row.crName}`}
              className="truncate font-medium text-primary-600 hover:text-primary-700 hover:underline dark:text-primary-400"
            >
              <DisplayName name={row.crName} displayName={row.displayName} />
            </Link>
            {row.startedBy && (
              <Link
                to={`/agents/${namespace}/${row.startedBy.agent}?session=${row.startedBy.name}`}
                title="Started by this session"
                className="text-[10px] font-mono px-1.5 py-0.5 rounded-md bg-stone-100 text-stone-600 hover:text-primary-600"
              >
                {row.startedBy.name}
              </Link>
            )}
          </span>
        ) : (
          <span className="text-stone-400">Direct</span>
        ),
    },
    {
      key: 'id',
      label: 'Local Job ID',
      mobileLabel: 'Local Job ID',
      render: (row) => <span className="font-mono text-xs text-stone-800">{row.localJobId || '—'}</span>,
    },
    ...(showAgentColumn
      ? [
          {
            key: 'agent',
            label: 'Agent',
            mobileLabel: 'Agent',
            render: (row: AgentJobRow) =>
              row.agentName ? (
                <Link
                  to={`/agents/${namespace}/${row.agentName}`}
                  className="text-stone-700 hover:text-primary-600 dark:hover:text-primary-400 transition-colors"
                >
                  {row.agentName}
                </Link>
              ) : (
                '—'
              ),
          },
        ]
      : []),
    { key: 'status', label: 'Status', mobileRole: 'state', render: (row) => <StatusBadge phase={runStatusLabel(row.status)} /> },
    {
      key: 'engine',
      label: 'Model / Engine',
      mobileRole: 'hidden',
      render: (row) => <span className="font-mono text-xs text-stone-600">{row.engine ? <EngineLabel engine={row.engine} /> : '—'}</span>,
    },
    {
      key: 'started',
      label: 'Started',
      mobileLabel: 'Started',
      render: (row) => <span className="font-mono text-xs text-stone-500">{row.startedAt ? formatDateTime(row.startedAt) : '—'}</span>,
    },
    {
      key: 'duration',
      label: 'Duration',
      mobileLabel: 'Duration',
      render: (row) => (
        <span className="font-mono text-xs text-stone-500">
          {formatDuration(row.status, row.startedAt, row.completedAt, row.duration)}
        </span>
      ),
    },
  ];

  return (
    <div className="rounded-xl border border-stone-200">
      <ResourceTable<AgentJobRow> rows={rows} columns={columns} getRowKey={(row) => row.key} emptyState={null} ariaLabel="Jobs" />
    </div>
  );
}
