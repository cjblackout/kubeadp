// Copyright Contributors to the kubeadp project

import React, { useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, {
  type Agent,
  type ContextInfo,
  type Project,
  type ProjectContextSpec,
  type ProjectCredentialSpec,
  type ProjectExternalSecretSpec,
  type ProjectSpec,
  engineDisplayName,
  formatHosts,
} from '../../api/client';
import { DisplayName } from '../../components/DisplayName';
import ProjectForm from '../../components/ProjectForm';
import StatusBadge from '../../components/StatusBadge';
import AgentStatusBadge from '../../components/AgentStatusBadge';
import { EngineLabel, EngineLogo } from '../../components/EngineLabel';
import ContextList from '../../components/ContextList';
import { useListAll, LIST_PAGE_SIZE } from '../../hooks/useListAll';
import ConditionsSection from '../../components/ConditionsSection';
import { EditIconButton } from '../../components/EditIconButton';
import ReferencePicker from '../../components/ReferencePicker';
import { resourceToYaml } from '../../lib/yaml';
import { useToast } from '../../contexts/ToastContext';
import ConfirmDialog from '../../components/ConfirmDialog';
import { DeleteIconButton } from '../../components/ActionIconButtons';
import { ResourceTable, type ResourceColumn } from '../../components/ResourceTable';
import { ageCol, countCol, nameLink, nsCol, useNamespacedList } from './columns';
import type { NsRow, ResourceDetailKindSpec } from './types';

const FolderIcon = () => (
  <svg
    className="w-7 h-7 text-stone-400"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.5"
    strokeLinecap="round"
    strokeLinejoin="round"
  >
    <path d="M22 19a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5l2 3h9a2 2 0 0 1 2 2z" />
  </svg>
);

const contextCount = (p: Project) =>
  (p.spec?.repos ?? p.repos ?? []).length +
  (p.spec?.contexts?.length ?? 0) +
  (p.spec?.skills?.length ?? 0);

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
      sync: c.git.sync
        ? { enabled: !!c.git.sync.enabled, interval: c.git.sync.interval, policy: c.git.sync.policy }
        : undefined,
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

function ProjectOverview({ row }: { row: NsRow<Project> }) {
  const project = row.item;
  const namespace = row.namespace;
  const queryClient = useQueryClient();
  const { addToast } = useToast();
  const [selectedAgentToAdd, setSelectedAgentToAdd] = useState('');
  const [agentToRemove, setAgentToRemove] = useState<string | null>(null);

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
      if (existingProjects.some((p) => p.name === project.name)) return;
      const nextProjects = [...existingProjects, { name: project.name }];
      await api.patchAgent(namespace, agentName, {
        generation: target?.generation,
        spec: { projects: nextProjects },
      });
    },
    onSuccess: () => {
      setSelectedAgentToAdd('');
      queryClient.invalidateQueries({ queryKey: ['project', namespace, project.name] });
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
      const remaining = existingProjects.filter((p) => p.name !== project.name);
      if (remaining.length === 0) {
        throw new Error('an Agent needs at least one Project');
      }
      await api.patchAgent(namespace, agentName, {
        generation: target?.generation,
        spec: { projects: remaining },
      });
    },
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['project', namespace, project.name] });
      queryClient.invalidateQueries({ queryKey: ['agents', namespace] });
      addToast('Agent removed from project', 'success');
    },
    onError: (err: Error) => {
      addToast(`Failed to remove agent: ${err.message}`, 'error');
    },
  });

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
        <Link
          to={`/agents/${namespace}/${agentName}`}
          className="font-medium text-primary-600 hover:text-primary-700 hover:underline"
        >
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
        return <EngineLabel engine={agent.engine || 'opencode'} />;
      },
    },
    {
      key: 'status',
      label: 'Status',
      mobileRole: 'state',
      render: (agentName) => {
        const agent = agentsByName.get(agentName);
        return agent ? (
          <AgentStatusBadge
            suspended={agent.serverStatus?.suspended}
            ready={agent.serverStatus?.ready}
            deleting={agent.serverStatus?.deleting}
          />
        ) : (
          '—'
        );
      },
    },
  ];

  const summary = [
    { label: 'Contexts', value: ctx2count(contexts.length) },
    { label: 'Agents', value: ctx2count(attachedAgentNames.length) },
    { label: 'Credentials', value: ctx2count(credentials.length) },
  ];
  function ctx2count(n: number) {
    return (
      <span className="font-display text-lg font-semibold text-stone-900">{n}</span>
    );
  }

  const sectionCls = 'bg-stone-50 rounded-xl p-5 border border-stone-100';

  return (
    <React.Fragment>
      <div className="grid grid-cols-2 sm:grid-cols-3 gap-4">
        {summary.map((s) => (
          <div key={s.label} className="bg-stone-50 rounded-xl p-4 border border-stone-100">
            <p className="text-[11px] font-display font-medium text-stone-500">{s.label}</p>
            <div className="mt-1">{s.value}</div>
          </div>
        ))}
      </div>

      {project.description && (
        <div className={sectionCls}>
          <h3 className="font-display text-sm font-semibold text-stone-800 mb-2">Description</h3>
          <p className="text-sm text-stone-600 whitespace-pre-wrap">{project.description}</p>
        </div>
      )}

      <div className={sectionCls}>
        <div className="flex items-center justify-between mb-3">
          <h3 className="font-display text-sm font-semibold text-stone-800">Contexts</h3>
          <EditIconButton to={`/projects/${namespace}/${project.name}/edit`} />
        </div>
        {contexts.length === 0 ? (
          <p className="text-sm text-stone-500">No contexts configured.</p>
        ) : (
          <ContextList
            title=""
            contexts={contexts.map(toContextInfo)}
            loadContent={(id) => api.getProjectContextContent(namespace, project.name, id)}
          />
        )}
      </div>

      <div className={sectionCls}>
        <div className="flex items-center justify-between mb-3">
          <h3 className="font-display text-sm font-semibold text-stone-800">Credentials</h3>
          <EditIconButton to={`/projects/${namespace}/${project.name}/edit`} />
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

      <div className={sectionCls}>
        <h3 className="font-display text-sm font-semibold text-stone-800 mb-3">Hindsight Memory</h3>
        <dl className="grid grid-cols-2 sm:grid-cols-3 gap-4 text-sm">
          {memRow('Status', effectiveSpec.hindsight?.enabled === true ? 'Enabled' : effectiveSpec.hindsight?.enabled === false ? 'Disabled' : 'Inherit')}
          {memRow('Memory Bank', effectiveSpec.hindsight?.bank || project.hindsightBank || 'Default', true)}
          {memRow('Project Tag', effectiveSpec.hindsight?.tag || '—', true)}
          {memRow('Automatic Recall', effectiveSpec.hindsight?.autoRecall === true ? 'Enabled' : effectiveSpec.hindsight?.autoRecall === false ? 'Disabled' : 'Inherit')}
          {memRow('Automatic Retention', effectiveSpec.hindsight?.autoRetain === true ? 'Enabled' : effectiveSpec.hindsight?.autoRetain === false ? 'Disabled' : 'Inherit')}
          {memRow('Save After Each Turn', effectiveSpec.hindsight?.turnSync ? 'Enabled' : 'Disabled')}
        </dl>
      </div>

      <div className={sectionCls}>
        <div className="flex flex-wrap items-center justify-between gap-3 mb-3">
          <h3 className="font-display text-sm font-semibold text-stone-800">Agents</h3>
          {availableAgentsToAdd.length > 0 && (
            <div className="flex items-center gap-2">
              <ReferencePicker
                kind="agent"
                namespace={namespace}
                value={selectedAgentToAdd}
                onChange={setSelectedAgentToAdd}
                options={availableAgentsToAdd.map((a) => ({
                  value: a.name,
                  label: `${a.name} — ${engineDisplayName(a.engine || 'opencode')}`,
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
              <DeleteIconButton
                label="Remove"
                disabled={detachAgentMutation.isPending}
                onClick={() => setAgentToRemove(agentName)}
              />
            )}
          />
        )}
      </div>

      {project.conditions && project.conditions.length > 0 && (
        <ConditionsSection conditions={project.conditions} />
      )}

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
        message={`This removes agent "${agentToRemove ?? ''}" from project "${project.name}". The agent restarts without the contexts and configuration of the project.`}
      />
    </React.Fragment>
  );
}

function memRow(label: string, value: string, mono = false) {
  return (
    <div key={label}>
      <dt className="text-xs text-stone-500">{label}</dt>
      <dd className={`font-medium text-stone-800 mt-0.5 ${mono ? 'font-mono' : ''}`}>{value}</dd>
    </div>
  );
}

export const projectsKind: ResourceDetailKindSpec<NsRow<Project>> = {
  id: 'projects',
  label: 'Project',
  noun: 'project',
  title: 'Projects',
  subtitle: 'Contexts, skills, credentials and memory shared by agents.',
  filterPlaceholder: 'Filter projects by name or description',
  defaultSort: ['name', 'asc'],
  queryKey: 'projects',
  editQueryKey: 'project',
  useList: ({ namespace, isAllNamespaces, filters }) =>
    useNamespacedList(
      'projects',
      namespace,
      isAllNamespaces,
      (ns) => api.listProjects(ns),
      (res) => res.projects || [],
      (p, ns) => `${p.namespace || ns}/${p.name}`,
      (p, ns, q) =>
        p.name.toLowerCase().includes(q) ||
        (p.displayName || '').toLowerCase().includes(q) ||
        (p.description || '').toLowerCase().includes(q) ||
        ns.toLowerCase().includes(q),
      filters.name,
    ),
  columns: (_rows, isAllNamespaces) => [
    nameLink(
      (r) => `/projects/${r.namespace}/${r.item.name}`,
      (r) => <DisplayName name={r.item.name} displayName={r.item.displayName} />,
      (r) => r.item.displayName || r.item.name,
    ),
    ...nsCol<NsRow<Project>>(isAllNamespaces, (r) => r.namespace),
    {
      key: 'state',
      label: 'State',
      mobileRole: 'state',
      sortValue: (r) => (r.item.valid ? 'Valid' : 'Pending'),
      render: ({ item }) => (
        <StatusBadge phase={item.valid ? 'Valid' : 'Pending'} tone={item.valid ? 'ok' : 'warn'} />
      ),
    },
    countCol('contexts', 'Contexts', (r) => contextCount(r.item)),
    countCol('agents', 'Agents', (r) => r.item.agents?.length ?? 0),
    ageCol((r) => r.item.createdAt),
  ],
  getRowKey: (r) => `${r.namespace}/${r.item.name}`,
  getName: (r) => r.item.name,
  selection: {
    actions: [
      {
        label: 'Delete',
        done: 'deleted',
        run: (r) => api.deleteProject(r.namespace, r.item.name),
        warning: 'This action cannot be undone.',
        danger: true,
      },
    ],
  },
  editPath: (r) => `/projects/${r.namespace}/${r.item.name}/edit`,
  deleteOne: (r) => api.deleteProject(r.namespace, r.item.name),
  empty: {
    icon: <FolderIcon />,
    title: 'No Projects',
    description: 'Contexts, skills, credentials and memory shared by agents.',
  },
  form: {
    renderCreate: ({ navigate, searchParams }) => (
      <ProjectForm
        mode="create"
        namespace={searchParams.get('namespace') || undefined}
        onSuccess={(p, ns) => navigate(`/projects/${ns}/${p.name}`)}
        onCancel={() => navigate('/projects')}
      />
    ),
    renderEdit: (r, { navigate }) => (
      <ProjectForm
        mode="edit"
        initial={r.item}
        onSuccess={(updated, ns) => navigate(`/projects/${ns}/${updated.name}`)}
        onCancel={() => navigate(`/projects/${r.item.namespace}/${r.item.name}`)}
      />
    ),
    edit: {
      fetchOne: async (ns, name) => ({ item: await api.getProject(ns!, name), namespace: ns! }),
    },
  },
  detail: {
    queryKey: (ns, name) => ['project', ns, name],
    load: async (ns, name) => ({ item: await api.getProject(ns!, name), namespace: ns! }),
    enabled: (ns, name) => Boolean(ns) && Boolean(name),
    getName: (r) => r.item.name,
    getDisplayName: (r) => r.item.displayName,
    status: ({ item: row }) => (
      <StatusBadge phase={row.item.valid ? 'Valid' : 'Pending'} tone={row.item.valid ? 'ok' : 'warn'} />
    ),
    namespaceChip: (ctx) => ctx.namespace,
    breadcrumbs: (label) => [{ label: 'Projects', to: '/projects' }, { label }],
    backTo: '/projects',
    backLabel: 'Projects',
    notFoundResource: 'Project',
    notFoundDetail: (name, ns) => `Project "${name}" not found in namespace "${ns}".`,
    deleteOne: (ns, name) => api.deleteProject(ns!, name),
    deleteTitle: 'Delete Project',
    deleteMessage: (ctx) =>
      `This removes the project "${ctx.name}" in "${ctx.namespace}" and its shared configuration (contexts, credentials). Agents that still reference it cannot be updated until they switch to another project.`,
    deleteToastMessage: (r) => `Project "${r.item.name}" deleted`,
    deleteErrorPrefix: 'Failed to delete project: ',
    deleteNavigate: '/projects',
    deleteInvalidate: ['projects'],
    raw: {
      queryKey: (ns, name) => ['project', ns, name],
      loadYaml: (_ns, _name, row) =>
        Promise.resolve(
          resourceToYaml({
            apiVersion: 'kubeadp.io/v1alpha1',
            kind: 'Project',
            metadata: {
              name: row.item.name,
              namespace: row.item.namespace || row.namespace,
            },
            spec: specFromProject(row.item),
            status: {
              valid: row.item.valid,
              ...(row.item.conditions ? { conditions: row.item.conditions } : {}),
            },
          }),
        ),
      resource: 'Project',
      subtitle: (ns, name) => `${ns}/${name}`,
    },
    editPath: (ctx) => `/projects/${ctx.namespace}/${ctx.name}/edit`,
    renderOverview: ({ item: row }) => <ProjectOverview row={row} />,
  },
};
