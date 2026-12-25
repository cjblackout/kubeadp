import React, { useState, useEffect, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import api, { Agent, agentHostsJobs, agentHostsSessions, engineDisplayName } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import AgentStatusBadge from '../components/AgentStatusBadge';
import TimeAgo from '../components/TimeAgo';
import EmptyState, { AgentIcon } from '../components/EmptyState';
import ResourceFilter from '../components/ResourceFilter';
import MultiSelect from '../components/MultiSelect';
import ConfirmDialog from '../components/ConfirmDialog';
import ResourceTable, {
  ResourceColumn,
  RowActionButton,
  RowActionLink,
  EditActionIcon,
  DeleteActionIcon,
} from '../components/ResourceTable';
import { useFilterState, useSortState, useListParam } from '../hooks/useFilterState';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { useNamespace } from '../contexts/NamespaceContext';
import { useToast } from '../contexts/ToastContext';
import { LABEL_AGENT_TEMPLATE, appendLabelSelector } from '../utils/labels';

const PAGE_SIZE = 20;

const STATUS_OPTIONS = [
  { value: 'live', label: 'Live' },
  { value: 'starting', label: 'Starting' },
  { value: 'suspended', label: 'Suspended' },
];

function getAgentStatus(agent: Agent): string {
  if (agent.serverStatus?.suspended) return 'suspended';
  if (agent.serverStatus?.ready) return 'live';
  return 'starting';
}

function AgentsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [currentPage, setCurrentPage] = useState(1);
  const [templateFilter, setTemplateFilter] = useListParam('template');
  const [statusFilter, setStatusFilter] = useListParam('status');
  const [filters, setFilters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');
  const [deleteTarget, setDeleteTarget] = useState<Agent | null>(null);

  useEffect(() => {
    setCurrentPage(1);
  }, [namespace, templateFilter.join(','), statusFilter.join(','), filters.name, filters.labelSelector, sort.key, sort.order]);

  const { data: templatesData } = useQuery({
    queryKey: ['templates-for-filter', namespace],
    queryFn: () =>
      isAllNamespaces
        ? api.listAllAgentTemplates({ limit: 100, sortOrder: 'asc' })
        : api.listAgentTemplates(namespace, { limit: 100, sortOrder: 'asc' }),
    staleTime: 60_000,
  });

  const templateOptions = useMemo(() => {
    const names = templatesData ? [...new Set(templatesData.templates.map((t) => t.name))] : [];
    return names.map((name) => ({ value: name, label: name }));
  }, [templatesData]);

  const { data: agents, isLoading, error, refetch } = useListAll<Agent>(
    ['agents', namespace, templateFilter.join(','), filters.name, filters.labelSelector],
    (offset) => {
      let labelSelector = filters.labelSelector || '';
      if (templateFilter.length === 1) {
        labelSelector = appendLabelSelector(labelSelector, `${LABEL_AGENT_TEMPLATE}=${templateFilter[0]}`);
      } else if (templateFilter.length > 1) {
        labelSelector = appendLabelSelector(labelSelector, `${LABEL_AGENT_TEMPLATE} in (${templateFilter.join(',')})`);
      }
      const params = {
        name: filters.name || undefined,
        labelSelector: labelSelector || undefined,
        limit: LIST_PAGE_SIZE,
        offset,
        sortOrder: 'desc' as const,
      };
      return (isAllNamespaces ? api.listAllAgents(params) : api.listAgents(namespace, params)).then(
        (res) => ({ items: res.agents, total: res.total }),
      );
    },
    {
      refetchInterval: (query) => {
        const agents = query.state.data;
        if (agents?.some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready)) return 5000;
        return false;
      },
    },
  );

  const filteredAgents = useMemo(() => {
    const list = agents || [];
    if (statusFilter.length === 0) return list;
    return list.filter((a) => statusFilter.includes(getAgentStatus(a)));
  }, [agents, statusFilter]);

  const columns = useMemo<ResourceColumn<Agent>[]>(() => {
    const cols: ResourceColumn<Agent>[] = [
      {
        key: 'name',
        label: 'Name',
        mobileRole: 'name',
        sortValue: (a) => a.name,
        render: (a) => (
          <Link
            to={`/agents/${a.namespace}/${a.name}`}
            className="text-stone-800 hover:text-primary-600 font-medium text-sm transition-colors"
          >
            {a.name}
          </Link>
        ),
      },
    ];
    if (isAllNamespaces) {
      cols.push({
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'NS',
        sortValue: (a) => a.namespace,
        render: (a) => <span className="text-stone-500 text-xs font-mono">{a.namespace}</span>,
      });
    }
    cols.push(
      {
        key: 'state',
        label: 'State',
        mobileRole: 'state',
        sortValue: (a) => getAgentStatus(a),
        render: (a) => (
          <AgentStatusBadge
            suspended={a.serverStatus?.suspended}
            ready={a.serverStatus?.ready}
          />
        ),
      },
      {
        key: 'engine',
        label: 'Engine',
        mobileLabel: 'Engine',
        sortValue: (a) => engineDisplayName(a.engine || 'opencode'),
        render: (a) => (
          <span className="text-xs font-mono text-stone-700">
            <EngineLabel engine={a.engine || 'opencode'} />
          </span>
        ),
      },
      {
        key: 'jobs',
        label: 'Jobs',
        hideBelow: 'md',
        mobileLabel: 'Jobs',
        align: 'right',
        sortValue: (a) => (agentHostsJobs(a) ? (a.runningJobs ?? 0) : -1),
        render: (a) =>
          agentHostsJobs(a) ? (
            <span className="text-xs font-mono text-stone-600 whitespace-nowrap">
              {a.runningJobs ?? '—'} / {a.maxConcurrentJobs ?? '∞'} Jobs
            </span>
          ) : (
            <span className="text-stone-400 text-xs">—</span>
          ),
      },
      {
        key: 'sessions',
        label: 'Sessions',
        hideBelow: 'md',
        mobileLabel: 'Sessions',
        align: 'right',
        sortValue: (a) => (agentHostsSessions(a) ? (a.sessionsCount ?? 0) : -1),
        render: (a) =>
          agentHostsSessions(a) ? (
            <span className="text-xs font-mono text-stone-600 whitespace-nowrap">
              {a.sessionsCount ?? 0} {(a.sessionsCount ?? 0) === 1 ? 'Session' : 'Sessions'}
            </span>
          ) : (
            <span className="text-stone-400 text-xs">—</span>
          ),
      },
      {
        key: 'team',
        label: 'Team',
        hideBelow: 'lg',
        mobileRole: 'hidden',
        sortValue: (a) => a.teamRef?.name || a.peerGroup || '',
        render: (a) => {
          const team = a.teamRef?.name || a.peerGroup;
          if (!team) return <span className="text-stone-400 text-xs">—</span>;
          return (
            <Link
              to={`/teams/${a.namespace}/${team}`}
              className="text-xs font-mono text-stone-600 hover:text-primary-600 transition-colors"
            >
              {team}
            </Link>
          );
        },
      },
      {
        key: 'projects',
        label: 'Projects',
        hideBelow: 'lg',
        mobileRole: 'hidden',
        sortValue: (a) => a.projects?.length ?? 0,
        render: (a) => {
          const names = (a.projects || []).map((p) => p.name);
          if (names.length === 0) return <span className="text-stone-400 text-xs">—</span>;
          return (
            <span className="text-xs text-stone-600 truncate max-w-[160px] inline-block align-bottom" title={names.join(', ')}>
              {names.join(', ')}
            </span>
          );
        },
      },
      {
        key: 'age',
        label: 'Age',
        mobileLabel: 'Age',
        sortValue: (a) => (a.createdAt ? new Date(a.createdAt).getTime() : 0),
        render: (a) => <span className="text-xs text-stone-500"><TimeAgo date={a.createdAt} /></span>,
      }
    );
    return cols;
  }, [isAllNamespaces]);

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteAgent(deleteTarget.namespace, deleteTarget.name);
      addToast(`Agent ${deleteTarget.name} deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['agents'] });
    } catch (err) {
      addToast(`Failed to delete agent: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };

  const totalCount = filteredAgents.length;
  const start = (currentPage - 1) * PAGE_SIZE;
  const pageRows = filteredAgents.slice(start, start + PAGE_SIZE);

  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Agents</h2>
          <p className="mt-1 text-sm text-stone-500">
            Browse available AI agents for job execution.
          </p>
        </div>
        <Link
          to="/agents/create"
          className="mt-4 sm:mt-0 inline-flex items-center gap-1.5 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M12 5v14M5 12h14" strokeLinecap="round" />
          </svg>
          New Agent
        </Link>
      </div>

      <div className="mb-4">
        <ResourceFilter
          filters={filters}
          onFilterChange={setFilters}
          placeholder="Filter agents by name..."
        >
          <MultiSelect
            options={STATUS_OPTIONS}
            selected={statusFilter}
            onChange={setStatusFilter}
            label="State"
          />
          {templateOptions.length > 0 && (
            <MultiSelect
              options={templateOptions}
              selected={templateFilter}
              onChange={setTemplateFilter}
              label="Template"
            />
          )}
        </ResourceFilter>
      </div>

      <ResourceTable
        rows={pageRows}
        columns={columns}
        getRowKey={(a) => `${a.namespace}/${a.name}`}
        isLoading={isLoading}
        error={error as Error | null}
        errorTitle="Error loading agents"
        onRetry={() => refetch()}
        sortKey={sort.key}
        sortOrder={sort.order}
        onSort={toggleSort}
        ariaLabel="Agents"
        emptyState={
          <EmptyState
            icon={<AgentIcon />}
            title="No Agents Found"
            description="Create an agent to run jobs or sessions."
            action={{ label: 'New Agent', to: '/agents/create' }}
            secondaryAction={{ label: 'View Templates', to: '/templates' }}
          />
        }
        rowActions={(a) => (
          <>
            <RowActionLink to={`/agents/${a.namespace}/${a.name}/edit`} title={`Edit ${a.name}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton
              variant="danger"
              title={`Delete ${a.name}`}
              onClick={() => setDeleteTarget(a)}
            >
              <DeleteActionIcon />
            </RowActionButton>
          </>
        )}
        pagination={{
          page: currentPage,
          pageSize: PAGE_SIZE,
          totalCount,
          hasMore: start + PAGE_SIZE < totalCount,
          onPageChange: setCurrentPage,
        }}
      />

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete Agent"
        message={`Are you sure you want to delete agent "${deleteTarget?.name}"? This action cannot be undone.`}
        confirmLabel="Delete"
        variant="danger"
        onConfirm={handleDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}

export default AgentsPage;
