import React, { useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, {
  Agent,
  Project,
  ProjectSpec,
  formatHosts,
  engineDisplayName,
  type ContextInfo,
  type ProjectContextSpec,
  type ProjectCredentialSpec,
  type ProjectExternalSecretSpec,
} from '../api/client';
import { DisplayName } from '../components/DisplayName';
import StatusBadge from '../components/StatusBadge';
import AgentStatusBadge from '../components/AgentStatusBadge';
import { EngineLabel, EngineLogo } from '../components/EngineLabel';
import ContextList from '../components/ContextList';
import { useListAll, LIST_PAGE_SIZE } from '../hooks/useListAll';
import ConditionsSection from '../components/ConditionsSection';
import { EditIconButton } from '../components/EditIconButton';
import ReferencePicker from '../components/ReferencePicker';
import { resourceToYaml } from '../lib/yaml';
import { useToast } from '../contexts/ToastContext';
import ConfirmDialog from '../components/ConfirmDialog';
import { DeleteIconButton } from '../components/ActionIconButtons';
import { ResourceTable, type ResourceColumn } from '../components/ResourceTable';
import ResourceDetailPage, { DetailCard, DetailGrid } from '../components/ResourceDetailPage';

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

const projectContexts = (spec: ProjectSpec): ProjectContextSpec[] => [
  ...(spec.repos ?? []).map((r): ProjectContextSpec => ({ name: r.name, description: r.description, type: 'Git', git: r.git })),
  ...(spec.contexts ?? []),
  ...(spec.skills ?? []).map((s): ProjectContextSpec => ({ name: s.name, type: 'Skill', skill: s.git ?? { repository: '' } })),
];

const credentialEntries = (spec: ProjectSpec): CredentialEntry[] => [
  ...(spec.credentials ?? []).map((credential): CredentialEntry => ({ kind: 'secret', credential })),
  ...(spec.externalSecrets ?? []).map((externalSecret): CredentialEntry => ({ kind: 'external', externalSecret })),
];

function toContextInfo(c: ProjectContextSpec): ContextInfo {
  return {
    name: c.name,
    description: c.description,
    type: c.type,
    mountPath: c.mountPath,
    text: c.text,
    configMap: c.configMap ? { name: c.configMap.name, key: c.configMap.key, optional: c.configMap.optional } : undefined,
    git: c.git
      ? {
          repository: c.git.repository,
          ref: c.git.ref,
          path: c.git.path,
          secretName: c.git.secretRef?.name,
          sync: c.git.sync ? { enabled: !!c.git.sync.enabled, interval: c.git.sync.interval, policy: c.git.sync.policy } : undefined,
        }
      : undefined,
    url: c.url ? { source: c.url.source } : undefined,
    skill: c.skill ? { repository: c.skill.repository, ref: c.skill.ref, path: c.skill.path } : undefined,
  };
}

const triLabel = (v: boolean | undefined) => (v === true ? 'Enabled' : v === false ? 'Disabled' : 'Inherit');

export const ProjectDetailPage: React.FC = () => {
  const { namespace = 'default', name = '' } = useParams();
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [selectedAgentToAdd, setSelectedAgentToAdd] = useState('');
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

  const attachAgentMutation = useMutation({
    mutationFn: async (agentName: string) => {
      const target = (agentsData || []).find((a) => a.name === agentName);
      const existingProjects = target?.projects || [];
      if (existingProjects.some((p) => p.name === name)) return;
      await api.patchAgent(namespace, agentName, {
        generation: target?.generation,
        spec: { projects: [...existingProjects, { name }] },
      });
    },
    onSuccess: () => {
      setSelectedAgentToAdd('');
      queryClient.invalidateQueries({ queryKey: ['project', namespace, name] });
      queryClient.invalidateQueries({ queryKey: ['agents', namespace] });
      addToast('Agent attached to project', 'success');
    },
    onError: (err: Error) => addToast(`Failed to attach agent: ${err.message}`, 'error'),
  });

  const detachAgentMutation = useMutation({
    mutationFn: async (agentName: string) => {
      const target = (agentsData || []).find((a) => a.name === agentName);
      const remaining = (target?.projects || []).filter((p) => p.name !== name);
      if (remaining.length === 0) throw new Error('an Agent needs at least one Project');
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
    onError: (err: Error) => addToast(`Failed to remove agent: ${err.message}`, 'error'),
  });

  const effectiveSpec = project ? specFromProject(project) : null;
  const contexts = effectiveSpec ? projectContexts(effectiveSpec) : [];
  const credentials = effectiveSpec ? credentialEntries(effectiveSpec) : [];
  const allAgents = agentsData || [];
  const agentsByName = new Map(allAgents.map((a) => [a.name, a]));
  const attachedAgentNames = project?.agents || [];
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
    <ResourceDetailPage
      breadcrumbs={[{ label: 'Projects', to: '/projects' }, { label: project?.displayName || project?.name || name }]}
      isLoading={isLoading}
      notFound={!project}
      error={error}
      errorResource="Project"
      notFoundDetail={`Project "${name}" not found in namespace "${namespace}".`}
      backTo="/projects"
      backLabel="Projects"
      title={project && <DisplayName name={project.name} displayName={project.displayName} />}
      titleBadges={project && <StatusBadge phase={project.valid ? 'Valid' : 'Pending'} tone={project.valid ? 'ok' : 'warn'} />}
      namespace={namespace}
      rawAction={
        project && effectiveSpec
          ? {
              queryKey: ['project', namespace, name],
              loadYaml: () =>
                resourceToYaml({
                  apiVersion: 'kubeadp.io/v1alpha1',
                  kind: 'Project',
                  metadata: { name: project.name, namespace: project.namespace || namespace },
                  spec: effectiveSpec,
                  status: { valid: project.valid, ...(project.conditions ? { conditions: project.conditions } : {}) },
                }),
              resource: 'Project',
              subtitle: `${namespace}/${name}`,
            }
          : undefined
      }
      editTo={project ? `/projects/${namespace}/${name}/edit` : undefined}
      deleteAction={
        project
          ? {
              title: 'Delete Project',
              message: `This removes the project "${name}" in "${namespace}" and its shared configuration (contexts, credentials). Agents that still reference it cannot be updated until they switch to another project.`,
              onDelete: () => api.deleteProject(namespace, name),
              successMessage: `Project "${name}" deleted`,
              navigateTo: '/projects',
              invalidateKeys: [['projects', namespace]],
            }
          : undefined
      }
      afterCard={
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
      }
    >
      {project && effectiveSpec && (
        <div className="p-6 space-y-6">
          <div className="grid grid-cols-2 sm:grid-cols-3 gap-4">
            {[
              { label: 'Contexts', count: contexts.length },
              { label: 'Agents', count: attachedAgentNames.length },
              { label: 'Credentials', count: credentials.length },
            ].map((m) => (
              <div key={m.label} className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                <p className="text-[11px] font-display font-medium text-stone-500">{m.label}</p>
                <p className="font-display text-lg font-semibold text-stone-900 mt-1">{m.count}</p>
              </div>
            ))}
          </div>

          {project.description && (
            <DetailCard title="Description">
              <p className="text-sm text-stone-600 whitespace-pre-wrap">{project.description}</p>
            </DetailCard>
          )}

          <DetailCard title="Contexts" action={<EditIconButton to={`/projects/${namespace}/${name}/edit`} />}>
            {contexts.length === 0 ? (
              <p className="text-sm text-stone-500">No contexts configured.</p>
            ) : (
              <ContextList
                title=""
                contexts={contexts.map(toContextInfo)}
                loadContent={(id) => api.getProjectContextContent(namespace, name, id)}
              />
            )}
          </DetailCard>

          <DetailCard title="Credentials" action={<EditIconButton to={`/projects/${namespace}/${name}/edit`} />}>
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
          </DetailCard>

          <DetailCard title="Hindsight Memory">
            <DetailGrid
              columns={3}
              fields={[
                { label: 'Status', value: <span className="font-medium">{triLabel(effectiveSpec.hindsight?.enabled)}</span> },
                { label: 'Memory Bank', value: <span className="font-mono">{effectiveSpec.hindsight?.bank || project.hindsightBank || 'Default'}</span> },
                { label: 'Project Tag', value: <span className="font-mono">{effectiveSpec.hindsight?.tag || '—'}</span> },
                { label: 'Automatic Recall', value: triLabel(effectiveSpec.hindsight?.autoRecall) },
                { label: 'Automatic Retention', value: triLabel(effectiveSpec.hindsight?.autoRetain) },
                { label: 'Save After Each Turn', value: effectiveSpec.hindsight?.turnSync ? 'Enabled' : 'Disabled' },
              ]}
            />
          </DetailCard>

          <DetailCard
            title="Agents"
            action={
              availableAgentsToAdd.length > 0 ? (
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
              ) : undefined
            }
          >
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
          </DetailCard>

          {project.conditions && project.conditions.length > 0 && (
            <ConditionsSection conditions={project.conditions} />
          )}
        </div>
      )}
    </ResourceDetailPage>
  );
};

export default ProjectDetailPage;
