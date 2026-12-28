import { DisplayName } from '../components/DisplayName';
import FactChip from '../components/FactChip';
import React, { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { Agent, Project, ProjectSpec, formatHosts, engineDisplayName } from '../api/client';
import StatusBadge from '../components/StatusBadge';
import AgentStatusBadge from '../components/AgentStatusBadge';
import { EngineLabel, EngineLogo } from '../components/EngineLabel';
import ContextList from '../components/ContextList';
import type { ContextInfo, ProjectContextSpec, ProjectCredentialSpec, ProjectExternalSecretSpec } from '../api/client';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import Breadcrumbs from '../components/Breadcrumbs';
import { ErrorState } from '../components/ErrorState';
import { DetailSkeleton } from '../components/Skeleton';
import ConditionsSection from '../components/ConditionsSection';
import RawButton from '../components/RawButton';
import { EditIconButton } from '../components/EditIconButton';
import ReferencePicker from '../components/ReferencePicker';
import { resourceToYaml } from '../lib/yaml';
import { useToast } from '../contexts/ToastContext';
import ConfirmDialog from '../components/ConfirmDialog';
import { DeleteIconButton } from '../components/ActionIconButtons';
import { ResourceTable, type ResourceColumn } from '../components/ResourceTable';

function specFromProject(project: Project): ProjectSpec {
  if (project.spec) {
    return {
      ...project.spec,
      displayName: project.spec.displayName ?? project.displayName,
      description: project.spec.description ?? project.description,
    };
  }
  return {
    displayName: project.displayName,
    description: project.description,
    repos: (project.repos || []).map((r) => ({
      name: r.name,
      git: { repository: r.url, ref: r.defaultBranch },
    })),
  };
}

type CredentialEntry =
  | { kind: 'secret'; credential: ProjectCredentialSpec }
  | { kind: 'external'; externalSecret: ProjectExternalSecretSpec };

const credentialName = (entry: CredentialEntry): string =>
  entry.kind === 'external' ? entry.externalSecret.name : entry.credential.name;

const CREDENTIAL_COLUMNS: ResourceColumn<CredentialEntry>[] = [
  {
    key: 'name',
    label: 'Name',
    mobileRole: 'name',
    render: (entry) => <span className="font-medium text-stone-800">{credentialName(entry)}</span>,
  },
  {
    key: 'source',
    label: 'Source',
    mobileLabel: 'Source',
    mobileLine: true,
    render: (entry) => (
      <span className="font-mono text-xs text-stone-600 break-all">
        {entry.kind === 'external'
          ? `${entry.externalSecret.storeRef.kind || 'ClusterSecretStore'}/${entry.externalSecret.storeRef.name}`
          : entry.credential.secretRef.name}
      </span>
    ),
  },
  {
    key: 'target',
    label: 'Target',
    mobileLabel: 'Target',
    mobileLine: true,
    render: (entry) => (
      <span className="font-mono text-xs text-stone-500 break-all">
        {entry.kind === 'external'
          ? `${(entry.externalSecret.data?.length || 0) + (entry.externalSecret.dataFrom?.length || 0)} mapping(s)`
          : entry.credential.env || entry.credential.mountPath || 'All keys as variables'}
      </span>
    ),
  },
  {
    key: 'type',
    label: 'Type',
    mobileRole: 'state',
    render: (entry) => (
      <span className="whitespace-nowrap rounded-md bg-stone-100 px-2 py-0.5 text-xs font-medium text-stone-600">
        {entry.kind === 'external' ? 'External Secret' : entry.credential.mountPath ? 'File' : 'Variable'}
      </span>
    ),
  },
];

/** Everything jobs and sessions get to work on or to read, in the shape of the context list. */
const projectContexts = (spec: ProjectSpec): ProjectContextSpec[] => [
  ...(spec.repos ?? []).map((r): ProjectContextSpec => ({ name: r.name, description: r.description, type: 'Git', git: r.git })),
  ...(spec.contexts ?? []),
  ...(spec.skills ?? []).map(
    (s): ProjectContextSpec => ({ name: s.name, type: 'Skill', skill: s.git ?? { repository: '' } }),
  ),
];
const credentialEntries = (spec: ProjectSpec): CredentialEntry[] => [
  ...(spec.credentials ?? []).map((credential): CredentialEntry => ({ kind: 'secret', credential })),
  ...(spec.externalSecrets ?? []).map((externalSecret): CredentialEntry => ({ kind: 'external', externalSecret })),
];

/** Maps a Project context spec (editable spec shape) to the read-only ContextInfo
 * shape used by the shared ContextList. */
function toContextInfo(c: ProjectContextSpec): ContextInfo {
  const info: ContextInfo = {
    name: c.name,
    description: c.description,
    type: c.type,
    mountPath: c.mountPath,
    text: c.text,
  };
  if (c.configMap) {
    info.configMap = { name: c.configMap.name, key: c.configMap.key, optional: c.configMap.optional };
  }
  if (c.git) {
    info.git = {
      repository: c.git.repository,
      ref: c.git.ref,
      path: c.git.path,
      secretName: c.git.secretRef?.name,
      sync: c.git.sync ? { enabled: !!c.git.sync.enabled, interval: c.git.sync.interval, policy: c.git.sync.policy } : undefined,
    };
  }
  if (c.url) {
    info.url = { source: c.url.source };
  }
  if (c.skill) {
    info.skill = { repository: c.skill.repository, ref: c.skill.ref, path: c.skill.path };
  }
  return info;
}

export const ProjectDetailPage: React.FC = () => {
  const { namespace = 'default', name = '' } = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [selectedAgentToAdd, setSelectedAgentToAdd] = useState('');
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [agentToRemove, setAgentToRemove] = useState<string | null>(null);

  const { data: project, isLoading, error } = useQuery({
    queryKey: ['project', namespace, name],
    queryFn: () => api.getProject(namespace, name),
  });

  const { data: agentsData } = useListAll<Agent>(
    ['project-agents', namespace],
    (offset) =>
      api.listAgents(namespace, { limit: LIST_PAGE_SIZE, offset }).then((res) => ({
        items: res.agents,
        total: res.total,
      })),
    { enabled: Boolean(namespace) },
  );

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteProject(namespace, name),
    onSuccess: () => {
      setDeleteOpen(false);
      queryClient.invalidateQueries({ queryKey: ['projects', namespace] });
      addToast(`Project "${name}" deleted`, 'success');
      navigate('/projects');
    },
    onError: (err: Error) => {
      addToast(`Failed to delete project: ${err.message}`, 'error');
    },
  });

  const attachAgentMutation = useMutation({
    mutationFn: async (agentName: string) => {
      const target = (agentsData || []).find((a) => a.name === agentName);
      const existingProjects = target?.projects || [];
      if (existingProjects.some((p) => p.name === name)) return;
      const nextProjects = [...existingProjects, { name }];
      await api.patchAgent(namespace, agentName, {
        generation: target?.generation,
        spec: { projects: nextProjects },
      });
    },
    onSuccess: () => {
      setSelectedAgentToAdd('');
      queryClient.invalidateQueries({ queryKey: ['project', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['agents', namespace] });
      addToast('Agent attached to project', 'success');
    },
    onError: (err: Error) => {
      addToast(`Failed to attach agent: ${err.message}`, 'error');
    },
  });

  const detachAgentMutation = useMutation({
    mutationFn: async (agentName: string) => {
      const target = (agentsData || []).find((a) => a.name === agentName);
      const existingProjects = target?.projects || [];
      const remaining = existingProjects.filter((p) => p.name !== name);
      if (remaining.length === 0) {
        throw new Error('an Agent needs at least one Project');
      }
      await api.patchAgent(namespace, agentName, {
        generation: target?.generation,
        spec: { projects: remaining },
      });
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['project', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['agents', namespace] });
      addToast('Agent removed from project', 'success');
    },
    onError: (err: Error) => {
      addToast(`Failed to remove agent: ${err.message}`, 'error');
    },
  });

  if (isLoading) {
    return (
      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        <DetailSkeleton />
      </div>
    );
  }

  if (error || !project) {
    return (
      <ErrorState
        error={error}
        resource="Project"
        notFoundDetail={`Project "${name}" not found in namespace "${namespace}".`}
        breadcrumbs={[{ label: 'Projects', to: '/projects' }, { label: name || '' }]}
        backTo="/projects"
        backLabel="Projects"
      />
    );
  }

  const effectiveSpec = specFromProject(project);
  const contexts = projectContexts(effectiveSpec);
  const credentials = credentialEntries(effectiveSpec);

  const allAgents = agentsData || [];
  const agentsByName = new Map(allAgents.map((a) => [a.name, a]));
  const attachedAgentNames = project.agents || [];
  const availableAgentsToAdd = allAgents.filter((a) => !attachedAgentNames.includes(a.name));

  const agentColumns: ResourceColumn<string>[] = [
    {
      key: 'name',
      label: 'Name',
      mobileRole: 'name',
      render: (agentName) => (
        <Link to={`/agents/${namespace}/${agentName}`} className="font-medium text-primary-600 hover:text-primary-700 hover:underline">
          {agentName}
        </Link>
      ),
    },
    {
      key: 'hosts',
      label: 'Hosts',
      mobileLabel: 'Hosts',
      render: (agentName) => {
        const agent = agentsByName.get(agentName);
        return <span className="text-stone-600">{agent ? formatHosts(agent.hosts) : '—'}</span>;
      },
    },
    {
      key: 'engine',
      label: 'Engine',
      render: (agentName) => {
        const agent = agentsByName.get(agentName);
        if (!agent) return '—';
        return (
          <span className="font-mono text-xs text-stone-600">
            <EngineLabel engine={agent.engine || 'opencode'} />
            {agent.engineSource === 'default' && <span className="text-stone-400 ml-1">(default)</span>}
          </span>
        );
      },
    },
    {
      key: 'status',
      label: 'Status',
      mobileRole: 'state',
      render: (agentName) => {
        const agent = agentsByName.get(agentName);
        return agent ? <AgentStatusBadge suspended={agent.serverStatus?.suspended} ready={agent.serverStatus?.ready} deleting={agent.serverStatus?.deleting} /> : '—';
      },
    },
  ];

  return (
    <div className="animate-fade-in">
      <Breadcrumbs
        items={[
          { label: 'Projects', to: '/projects' },
          { label: project.displayName || project.name },
        ]}
      />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900 break-words">
                  <DisplayName name={project.name} displayName={project.displayName} />
                </h2>
                <StatusBadge phase={project.valid ? 'Valid' : 'Pending'} tone={project.valid ? 'ok' : 'warn'} />
              </div>
              <div className="mt-1.5">
                <FactChip label="Namespace">{namespace}</FactChip>
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
              <RawButton
                queryKey={['project', namespace, name]}
                loadYaml={() =>
                  resourceToYaml({
                    apiVersion: 'kubeadp.io/v1alpha1',
                    kind: 'Project',
                    metadata: {
                      name: project.name,
                      namespace: project.namespace || namespace,
                    },
                    spec: effectiveSpec,
                    status: {
                      valid: project.valid,
                      ...(project.conditions ? { conditions: project.conditions } : {}),
                    },
                  })
                }
                resource="Project"
                subtitle={`${namespace}/${name}`}
              />
              <EditIconButton to={`/projects/${namespace}/${name}/edit`} />
              <DeleteIconButton onClick={() => setDeleteOpen(true)} disabled={deleteMutation.isPending} />
            </div>
          </div>
        </div>

        <div className="p-6">
          <div className="space-y-6">
              {/* Summary metrics */}
              <div className="grid grid-cols-2 sm:grid-cols-3 gap-4">
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500">Contexts</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {contexts.length}
                  </p>
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500">Agents</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {attachedAgentNames.length}
                  </p>
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500">Credentials</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {credentials.length}
                  </p>
                </div>
              </div>

              {project.description && (
                <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                  <h3 className="font-display text-sm font-semibold text-stone-800 mb-2">
                    Description
                  </h3>
                  <p className="text-sm text-stone-600 whitespace-pre-wrap">
                    {project.description}
                  </p>
                </div>
              )}

              {/* Contexts Table */}
              <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                <div className="flex items-center justify-between mb-3">
                  <h3 className="font-display text-sm font-semibold text-stone-800">
                    Contexts
                  </h3>
                  <EditIconButton to={`/projects/${namespace}/${name}/edit`} />
                </div>
                {contexts.length === 0 ? (
                  <p className="text-sm text-stone-500">No contexts configured.</p>
                ) : (
                  <ContextList
                    title=""
                    contexts={contexts.map(toContextInfo)}
                    loadContent={(id) => api.getProjectContextContent(namespace, name, id)}
                  />
                )}
              </div>

              {/* Credentials Table */}
              <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                <div className="flex items-center justify-between mb-3">
                  <h3 className="font-display text-sm font-semibold text-stone-800">
                    Credentials
                  </h3>
                  <EditIconButton to={`/projects/${namespace}/${name}/edit`} />
                </div>
                {credentials.length === 0 ? (
                  <p className="text-sm text-stone-500">No credentials configured.</p>
                ) : (
                  <ResourceTable<CredentialEntry>
                    rows={credentials}
                    columns={CREDENTIAL_COLUMNS}
                    getRowKey={(entry) => `${entry.kind}/${credentialName(entry)}`}
                    emptyState={null}
                    ariaLabel="Credentials"
                  />
                )}
              </div>

              {/* Hindsight Memory */}
              <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">
                  Hindsight Memory
                </h3>
                <dl className="grid grid-cols-2 sm:grid-cols-3 gap-4 text-sm">
                  <div>
                    <dt className="text-xs text-stone-500">Status</dt>
                    <dd className="font-medium text-stone-800 mt-0.5">
                      {effectiveSpec.hindsight?.enabled === true
                        ? 'Enabled'
                        : effectiveSpec.hindsight?.enabled === false
                          ? 'Disabled'
                          : 'Inherit'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-500">Memory Bank</dt>
                    <dd className="font-mono text-stone-800 mt-0.5">
                      {effectiveSpec.hindsight?.bank || project.hindsightBank || 'Default'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-500">Project Tag</dt>
                    <dd className="font-mono text-stone-800 mt-0.5">
                      {effectiveSpec.hindsight?.tag || '—'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-500">Automatic Recall</dt>
                    <dd className="text-stone-800 mt-0.5">
                      {effectiveSpec.hindsight?.autoRecall === true
                        ? 'Enabled'
                        : effectiveSpec.hindsight?.autoRecall === false
                          ? 'Disabled'
                          : 'Inherit'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-500">Automatic Retention</dt>
                    <dd className="text-stone-800 mt-0.5">
                      {effectiveSpec.hindsight?.autoRetain === true
                        ? 'Enabled'
                        : effectiveSpec.hindsight?.autoRetain === false
                          ? 'Disabled'
                          : 'Inherit'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-500">Save After Each Turn</dt>
                    <dd className="text-stone-800 mt-0.5">
                      {effectiveSpec.hindsight?.turnSync ? 'Enabled' : 'Disabled'}
                    </dd>
                  </div>
                </dl>
              </div>

              {/* Agents Table */}
              <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                <div className="flex flex-wrap items-center justify-between gap-3 mb-3">
                  <h3 className="font-display text-sm font-semibold text-stone-800">
                    Agents
                  </h3>
                  {availableAgentsToAdd.length > 0 && (
                    <div className="flex items-center gap-2">
                      <ReferencePicker
                        kind="agent"
                        namespace={namespace}
                        value={selectedAgentToAdd}
                        onChange={setSelectedAgentToAdd}
                        options={availableAgentsToAdd.map((a) => ({
                          value: a.name,
                          label: `${a.name} — ${engineDisplayName(a.engine || 'opencode')}${a.engineSource === 'default' ? ' (default)' : ''}`,
                          icon: <EngineLogo engine={a.engine || 'opencode'} />,
                        }))}
                        placeholder="Select agent"
                        size="sm"
                        aria-label="Select Agent to Add"
                        className="min-w-[180px]"
                      />
                      <button
                        type="button"
                        disabled={!selectedAgentToAdd || attachAgentMutation.isPending}
                        onClick={() => selectedAgentToAdd && attachAgentMutation.mutate(selectedAgentToAdd)}
                        className="px-3 py-1.5 text-xs font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 transition-colors"
                      >
                        {attachAgentMutation.isPending ? 'Adding...' : 'Add Agent'}
                      </button>
                    </div>
                  )}
                </div>
                {attachedAgentNames.length === 0 ? (
                  <p className="text-sm text-stone-500">No agents attached.</p>
                ) : (
                  <ResourceTable<string>
                    rows={attachedAgentNames}
                    columns={agentColumns}
                    getRowKey={(agentName) => agentName}
                    emptyState={null}
                    ariaLabel="Agents"
                    rowActions={(agentName) => (
                      <DeleteIconButton label="Remove" disabled={detachAgentMutation.isPending} onClick={() => setAgentToRemove(agentName)} />
                    )}
                  />
                )}
              </div>

              {project.conditions && project.conditions.length > 0 && (
                <ConditionsSection conditions={project.conditions} />
              )}
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={agentToRemove !== null}
        title="Remove Agent"
        variant="danger"
        confirmLabel="Remove"
        busy={detachAgentMutation.isPending}
        onConfirm={() => {
          if (agentToRemove) detachAgentMutation.mutate(agentToRemove, { onSettled: () => setAgentToRemove(null) });
        }}
        onCancel={() => setAgentToRemove(null)}
        message={`This removes agent "${agentToRemove ?? ''}" from project "${name}". The agent restarts without the contexts and configuration of the project.`}
      />

      <ConfirmDialog
        open={deleteOpen}
        title="Delete Project"
        variant="danger"
        confirmLabel="Delete"
        busy={deleteMutation.isPending}
        onConfirm={() => deleteMutation.mutate()}
        onCancel={() => setDeleteOpen(false)}
        message={`This removes the project "${name}" in "${namespace}" and its shared configuration (contexts, credentials). Agents that still reference it cannot be updated until they switch to another project.`}
      />
    </div>
  );
};

export default ProjectDetailPage;
