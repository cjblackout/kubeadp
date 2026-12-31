import React, { useState, useMemo } from 'react';
import { Link } from 'react-router-dom';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import api, { Agent, agentHostsJobs, agentHostsSessions, engineDisplayName, formatHosts } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import AgentStatusBadge from '../components/AgentStatusBadge';
import TimeAgo from '../components/TimeAgo';
import EmptyState, { AgentIcon } from '../components/EmptyState';
import ResourceFilter from '../components/ResourceFilter';
import ConfirmDialog from '../components/ConfirmDialog';
import { PauseIcon, PlayIcon } from '../components/ActionIconButtons';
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
import CreateButton from '../components/CreateButton';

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
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [templateFilter] = useListParam('template');
  const [statusFilter] = useListParam('status');
  const [filters] = useFilterState();
  const [sort, toggleSort] = useSortState('name', 'asc');
  const [deleteTarget, setDeleteTarget] = useState<Agent | null>(null);
  const [suspendPending, setSuspendPending] = useState<string | null>(null);

  const toggleSuspend = async (a: Agent) => {
    const key = `${a.namespace}/${a.name}`;
    const suspended = !!a.serverStatus?.suspended;
    setSuspendPending(key);
    try {
      if (suspended) {
        await api.resumeAgent(a.namespace, a.name);
        addToast(`Agent "${a.name}" resumed`, 'success');
      } else {
        await api.suspendAgent(a.namespace, a.name);
        addToast(`Agent "${a.name}" suspended`, 'success');
      }
      void queryClient.invalidateQueries({ queryKey: ['agents'] });
    } catch (err) {
      addToast(
        `Failed to ${suspended ? 'resume' : 'suspend'} agent: ${(err as Error).message}`,
        'error',
      );
    } finally {
      setSuspendPending(null);
    }
  };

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
    if (isAllNamespaces) {
      cols.push({
        key: 'namespace',
        label: 'Namespace',
        mobileLabel: 'Namespace',
        sortValue: (a) => a.namespace,
        render: (a) => <span className="text-stone-500 text-xs font-mono">{a.namespace}</span>,
      });
    }
    cols.push(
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
        key: 'hosts',
        label: 'Hosts',
        hideBelow: 'md',
        mobileLabel: 'Hosts',
        sortValue: (a) => formatHosts(a.hosts),
        render: (a) => <span className="text-xs text-stone-600">{formatHosts(a.hosts)}</span>,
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
        render: (a) => <span className="text-xs text-stone-500"><TimeAgo age date={a.createdAt} /></span>,
      }
    );
    return cols;
  }, [isAllNamespaces]);

  const handleDelete = async () => {
    if (!deleteTarget) return;
    try {
      await api.deleteAgent(deleteTarget.namespace, deleteTarget.name);
      addToast(`Agent "${deleteTarget.name}" deleted`, 'success');
      queryClient.invalidateQueries({ queryKey: ['agents'] });
    } catch (err) {
      addToast(`Failed to delete agent: ${(err as Error).message}`, 'error');
    } finally {
      setDeleteTarget(null);
    }
  };


  return (
    <div className="animate-fade-in">
      <div className="sm:flex sm:items-center sm:justify-between gap-4 mb-6">
        <div>
          <h2 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Agents</h2>
          <p className="mt-1 text-sm text-stone-500">
            Agents with their jobs and sessions.
          </p>
        </div>
        <CreateButton items={[{ label: 'Agent', to: '/agents/create' }]} className="mt-4 sm:mt-0" />
      </div>

      <div className="mb-4">
        <ResourceFilter
          placeholder="Filter agents by name"
          selects={[
            { param: 'status', label: 'State', options: STATUS_OPTIONS },
            { param: 'template', label: 'Template', options: templateOptions },
          ]}
        />
      </div>

      <ResourceTable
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
        rowActions={(a) => (
          <>
            <RowActionLink to={`/agents/${a.namespace}/${a.name}/edit`} title={`Edit ${a.name}`}>
              <EditActionIcon />
            </RowActionLink>
            <RowActionButton
              variant={a.serverStatus?.suspended ? 'success' : 'warning'}
              title={a.serverStatus?.suspended ? `Resume ${a.name}` : `Suspend ${a.name}`}
              onClick={() => toggleSuspend(a)}
              disabled={suspendPending === `${a.namespace}/${a.name}`}
            >
              {a.serverStatus?.suspended ? <PlayIcon /> : <PauseIcon />}
            </RowActionButton>
            <RowActionButton
              variant="danger"
              title={`Delete ${a.name}`}
              onClick={() => setDeleteTarget(a)}
            >
              <DeleteActionIcon />
            </RowActionButton>
          </>
        )}
        paged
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
