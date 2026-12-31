import React, { useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api, { Agent, agentHostsJobs, agentHostsSessions, engineDisplayName } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import AgentStatusBadge from '../components/AgentStatusBadge';
import EmptyState, { AgentIcon } from '../components/EmptyState';
import { type ResourceColumn } from '../components/ResourceTable';
import ResourceListPage, { namespaceColumn, ageColumn } from '../components/ResourceListPage';
import { useFilterState, useSortState, useListParam } from '../hooks/useFilterState';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import { useNamespace } from '../contexts/NamespaceContext';
import { LABEL_AGENT_TEMPLATE, appendLabelSelector } from '../utils/labels';

const STATUS_OPTIONS = [
  { value: 'live', label: 'Live' },
  { value: 'starting', label: 'Starting' },
  { value: 'suspended', label: 'Suspended' },
  { value: 'deleting', label: 'Deleting' },
];

function getAgentStatus(agent: Agent): string {
  if (agent.serverStatus?.deleting) return 'deleting';
  if (agent.serverStatus?.suspended) return 'suspended';
  if (agent.serverStatus?.ready) return 'live';
  return 'starting';
}

function AgentsPage() {
  const { namespace, isAllNamespaces } = useNamespace();
  const [templateFilter] = useListParam('template');
  const [statusFilter] = useListParam('status');
  const [filters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');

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
        const list = query.state.data;
        if (list?.some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready)) return 5000;
        return 15000;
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
    if (isAllNamespaces) cols.push(namespaceColumn((a) => a.namespace));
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
            deleting={a.serverStatus?.deleting}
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
              {a.runningJobs ?? '—'} / {a.maxConcurrentJobs ?? '∞'}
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
              {a.sessionsCount ?? '—'}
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
      ageColumn((a) => a.createdAt),
    );
    return cols;
  }, [isAllNamespaces]);

  return (
    <ResourceListPage
      title="Agents"
      description="Agents with their jobs and sessions."
      createItems={[{ label: 'Agent', to: '/agents/create' }]}
      filterProps={{
        placeholder: 'Filter agents by name',
        selects: [
          { param: 'status', label: 'State', options: STATUS_OPTIONS },
          { param: 'template', label: 'Template', options: templateOptions },
        ],
      }}
      rows={filteredAgents}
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
          description="Agents run jobs and host sessions."
          link={{ label: 'View Templates', to: '/templates' }}
        />
      }
      editPath={(a) => `/agents/${a.namespace}/${a.name}/edit`}
      deleteConfig={{
        title: 'Delete Agent',
        label: (a) => a.name,
        onDelete: (a) => api.deleteAgent(a.namespace, a.name),
        invalidateKeys: [['agents']],
      }}
    />
  );
}

export default AgentsPage;
