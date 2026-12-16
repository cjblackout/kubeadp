import React, { useEffect, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { Agent, Project, ProjectSpec, engineDisplayName } from '../api/client';
import Breadcrumbs from '../components/Breadcrumbs';
import { DetailSkeleton } from '../components/Skeleton';
import ConditionsSection from '../components/ConditionsSection';
import RawButton from '../components/RawButton';
import ReferencePicker from '../components/ReferencePicker';
import { resourceToYaml } from '../lib/yaml';
import { useToast } from '../contexts/ToastContext';
import ProjectSpecForm, {
  cleanProjectSpec,
  getUnifiedContexts,
  getUnifiedCredentials,
  validateProjectSpec,
} from '../components/ProjectSpecForm';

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

function agentStatusLabel(agent?: Agent): { label: string; className: string } {
  if (!agent) {
    return { label: 'Unknown', className: 'bg-stone-100 text-stone-600' };
  }
  if (agent.serverStatus?.suspended) {
    return { label: 'Suspended', className: 'bg-amber-50 text-amber-700' };
  }
  if (agent.serverStatus?.ready) {
    return { label: 'Ready', className: 'bg-emerald-50 text-emerald-700' };
  }
  return { label: 'Pending', className: 'bg-stone-100 text-stone-600' };
}

export const ProjectDetailPage: React.FC = () => {
  const { namespace = 'default', name = '' } = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [activeTab, setActiveTab] = useState<'overview' | 'settings'>('overview');
  const [spec, setSpec] = useState<ProjectSpec>({});
  const [validationErrors, setValidationErrors] = useState<string[]>([]);
  const [openDrafts, setOpenDrafts] = useState<string[]>([]);
  const [selectedAgentToAdd, setSelectedAgentToAdd] = useState('');

  const { data: project, isLoading, error } = useQuery({
    queryKey: ['project', namespace, name],
    queryFn: () => api.getProject(namespace, name),
  });

  const { data: agentsData } = useQuery({
    queryKey: ['agents', namespace],
    queryFn: () => api.listAgents(namespace),
    enabled: Boolean(namespace),
  });

  useEffect(() => {
    if (project) {
      setSpec(specFromProject(project));
    }
  }, [project]);

  const updateMutation = useMutation({
    mutationFn: (nextSpec: ProjectSpec) => api.updateProject(namespace, name, nextSpec),
    onSuccess: (updated) => {
      queryClient.setQueryData(['project', namespace, name], updated);
      queryClient.invalidateQueries({ queryKey: ['projects', namespace] });
      addToast(`Project "${name}" updated`, 'success');
    },
    onError: (err: Error) => {
      addToast(`Failed to update project: ${err.message}`, 'error');
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => api.deleteProject(namespace, name),
    onSuccess: () => {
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
      const target = (agentsData?.agents || []).find((a) => a.name === agentName);
      const existingProjects = target?.projects || [];
      if (existingProjects.some((p) => p.name === name)) return;
      const nextProjects = [...existingProjects, { name }];
      await api.updateAgent(namespace, agentName, {
        name: agentName,
        projects: nextProjects,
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
      const target = (agentsData?.agents || []).find((a) => a.name === agentName);
      const existingProjects = target?.projects || [];
      const remaining = existingProjects.filter((p) => p.name !== name);
      const nextProjects = remaining.length > 0 ? remaining : [{ name: 'default' }];
      await api.updateAgent(namespace, agentName, {
        name: agentName,
        projects: nextProjects,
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

  const handleSave = (e: React.FormEvent) => {
    e.preventDefault();
    if (openDrafts.length > 0) {
      setValidationErrors(
        openDrafts.map((label) => `You have an unfinished ${label} entry. Add or cancel it before saving.`),
      );
      return;
    }
    const errs = validateProjectSpec(spec);
    if (errs.length > 0) {
      setValidationErrors(errs);
      return;
    }
    setValidationErrors([]);
    updateMutation.mutate(cleanProjectSpec(spec));
  };

  if (isLoading) {
    return (
      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        <DetailSkeleton />
      </div>
    );
  }

  if (error) {
    return (
      <div className="bg-red-50 border border-red-200 rounded-xl p-5">
        <p className="text-red-700 text-sm">
          Error loading project: {(error as Error).message}
        </p>
      </div>
    );
  }

  if (!project) {
    return (
      <div className="bg-white rounded-xl border-0 shadow-card p-8 text-center text-stone-500">
        <p>Project "{name}" not found in namespace "{namespace}".</p>
      </div>
    );
  }

  const effectiveSpec = specFromProject(project);
  const unifiedContexts = getUnifiedContexts(effectiveSpec);
  const unifiedCredentials = getUnifiedCredentials(effectiveSpec);
  const plugins = effectiveSpec.plugins || [];

  const allAgents = agentsData?.agents || [];
  const agentsByName = new Map(allAgents.map((a) => [a.name, a]));
  const attachedAgentNames = project.agents || [];
  const availableAgentsToAdd = allAgents.filter((a) => !attachedAgentNames.includes(a.name));

  return (
    <div className="animate-fade-in">
      <Breadcrumbs
        items={[
          { label: 'Projects', to: '/projects' },
          { label: namespace, isNamespace: true },
          { label: project.displayName || project.name },
        ]}
      />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-[60%] sm:min-w-0 flex-1">
              <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
                <h2 className="font-display text-xl font-bold text-stone-900">
                  {project.displayName || project.name}
                </h2>
                <span
                  className={`px-2 py-0.5 rounded-full text-xs font-medium ${
                    project.valid
                      ? 'bg-emerald-50 text-emerald-700'
                      : 'bg-amber-50 text-amber-700'
                  }`}
                >
                  {project.valid ? 'Valid' : 'Pending'}
                </span>
              </div>
              <p className="text-xs text-stone-400 mt-0.5 font-mono">
                {project.name} · {namespace}
              </p>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              <button
                type="button"
                onClick={() => deleteMutation.mutate()}
                disabled={deleteMutation.isPending}
                className="px-3 py-1.5 text-xs font-medium text-rose-700 bg-rose-50 hover:bg-rose-100 rounded-lg transition-colors disabled:opacity-50"
              >
                {deleteMutation.isPending ? 'Deleting...' : 'Delete Project'}
              </button>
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
            </div>
          </div>
        </div>

        {/* Tabs */}
        <div className="tabbar">
          <nav className="tabbar-nav">
            <button
              type="button"
              onClick={() => setActiveTab('overview')}
              className={`tab ${activeTab === 'overview' ? 'tab-active' : 'tab-idle'}`}
            >
              Overview
            </button>
            <button
              type="button"
              onClick={() => setActiveTab('settings')}
              className={`tab ${activeTab === 'settings' ? 'tab-active' : 'tab-idle'}`}
            >
              Settings
            </button>
          </nav>
        </div>

        <div className="p-6">
          {activeTab === 'overview' ? (
            <div className="space-y-6">
              {/* Summary metrics */}
              <div className="grid grid-cols-2 sm:grid-cols-4 gap-4">
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Contexts</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {unifiedContexts.length}
                  </p>
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Agents</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {attachedAgentNames.length}
                  </p>
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Credentials</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {unifiedCredentials.length}
                  </p>
                </div>
                <div className="bg-stone-50 rounded-xl p-4 border border-stone-100">
                  <p className="text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">Plugins</p>
                  <p className="font-display text-lg font-semibold text-stone-900 mt-1">
                    {plugins.length}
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
                  <button
                    type="button"
                    onClick={() => setActiveTab('settings')}
                    className="text-xs font-medium text-primary-600 hover:text-primary-700"
                  >
                    Manage Contexts
                  </button>
                </div>
                {unifiedContexts.length === 0 ? (
                  <p className="text-sm text-stone-500">No contexts configured.</p>
                ) : (
                  <div className="overflow-x-auto rounded-lg border border-stone-200 bg-white">
                    <table className="min-w-full divide-y divide-stone-200 text-sm">
                      <thead className="bg-stone-50 text-left text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">
                        <tr>
                          <th className="px-4 py-2.5">Name</th>
                          <th className="px-4 py-2.5">Type</th>
                          <th className="px-4 py-2.5">Source</th>
                          <th className="px-4 py-2.5">Target</th>
                          <th className="px-4 py-2.5 text-right">Actions</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-stone-100">
                        {unifiedContexts.map((c, i) => {
                          const source =
                            c.type === 'Git'
                              ? c.git?.repository || '—'
                              : c.type === 'Skill'
                                ? c.skill?.repository || '—'
                                : c.type === 'ConfigMap'
                                  ? c.configMap?.name || '—'
                                  : c.type === 'URL'
                                    ? c.url?.source || '—'
                                    : c.type === 'Runtime'
                                      ? 'Platform runtime'
                                      : c.text?.slice(0, 40) || '—';
                          return (
                            <tr key={i}>
                              <td className="px-4 py-2.5 font-medium text-stone-800">
                                {c.name || `context-${i + 1}`}
                              </td>
                              <td className="px-4 py-2.5">
                                <span className="px-2 py-0.5 rounded bg-stone-100 text-stone-700 text-xs font-medium">
                                  {c.type}
                                </span>
                              </td>
                              <td className="px-4 py-2.5 font-mono text-xs text-stone-600 max-w-xs truncate">
                                {source}
                              </td>
                              <td className="px-4 py-2.5 font-mono text-xs text-stone-500">
                                {c.mountPath || (c.type === 'Skill' ? `/skills/${c.name || i + 1}` : 'Default (agent context file)')}
                              </td>
                              <td className="px-4 py-2.5 text-right">
                                <button
                                  type="button"
                                  onClick={() => setActiveTab('settings')}
                                  className="text-xs font-medium text-primary-600 hover:text-primary-700"
                                >
                                  Edit
                                </button>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>

              {/* Credentials Table */}
              <div className="bg-stone-50 rounded-xl p-5 border border-stone-100">
                <div className="flex items-center justify-between mb-3">
                  <h3 className="font-display text-sm font-semibold text-stone-800">
                    Credentials
                  </h3>
                  <button
                    type="button"
                    onClick={() => setActiveTab('settings')}
                    className="text-xs font-medium text-primary-600 hover:text-primary-700"
                  >
                    Manage Credentials
                  </button>
                </div>
                {unifiedCredentials.length === 0 ? (
                  <p className="text-sm text-stone-500">No credentials configured.</p>
                ) : (
                  <div className="overflow-x-auto rounded-lg border border-stone-200 bg-white">
                    <table className="min-w-full divide-y divide-stone-200 text-sm">
                      <thead className="bg-stone-50 text-left text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">
                        <tr>
                          <th className="px-4 py-2.5">Name</th>
                          <th className="px-4 py-2.5">Type</th>
                          <th className="px-4 py-2.5">Source</th>
                          <th className="px-4 py-2.5">Target</th>
                          <th className="px-4 py-2.5 text-right">Actions</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-stone-100">
                        {unifiedCredentials.map((entry, i) => (
                          <tr key={i}>
                            <td className="px-4 py-2.5 font-medium text-stone-800">
                              {entry.kind === 'external'
                                ? entry.externalSecret?.name
                                : entry.credential?.name}
                            </td>
                            <td className="px-4 py-2.5">
                              <span className="px-2 py-0.5 rounded bg-stone-100 text-stone-700 text-xs font-medium">
                                {entry.kind === 'external'
                                  ? 'External Secret'
                                  : entry.kind === 'env'
                                    ? 'Environment Secret'
                                    : 'Mounted Secret'}
                              </span>
                            </td>
                            <td className="px-4 py-2.5 font-mono text-xs text-stone-600">
                              {entry.kind === 'external'
                                ? `${entry.externalSecret?.storeRef?.kind || 'ClusterSecretStore'}/${entry.externalSecret?.storeRef?.name}`
                                : entry.credential?.secretRef.name}
                            </td>
                            <td className="px-4 py-2.5 font-mono text-xs text-stone-500">
                              {entry.kind === 'external'
                                ? `${(entry.externalSecret?.data?.length || 0) + (entry.externalSecret?.dataFrom?.length || 0)} mapping(s)`
                                : entry.credential?.env || entry.credential?.mountPath || 'All keys as env'}
                            </td>
                            <td className="px-4 py-2.5 text-right">
                              <button
                                type="button"
                                onClick={() => setActiveTab('settings')}
                                className="text-xs font-medium text-primary-600 hover:text-primary-700"
                              >
                                Edit
                              </button>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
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
                    <dt className="text-xs text-stone-500">Auto Recall</dt>
                    <dd className="text-stone-800 mt-0.5">
                      {effectiveSpec.hindsight?.autoRecall === true
                        ? 'Enabled'
                        : effectiveSpec.hindsight?.autoRecall === false
                          ? 'Disabled'
                          : 'Inherit'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-500">Auto Retain</dt>
                    <dd className="text-stone-800 mt-0.5">
                      {effectiveSpec.hindsight?.autoRetain === true
                        ? 'Enabled'
                        : effectiveSpec.hindsight?.autoRetain === false
                          ? 'Disabled'
                          : 'Inherit'}
                    </dd>
                  </div>
                  <div>
                    <dt className="text-xs text-stone-500">Per-Turn Sync</dt>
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
                        }))}
                        placeholder="Select agent..."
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
                  <div className="overflow-x-auto rounded-lg border border-stone-200 bg-white">
                    <table className="min-w-full divide-y divide-stone-200 text-sm">
                      <thead className="bg-stone-50 text-left text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider">
                        <tr>
                          <th className="px-4 py-2.5">Name</th>
                          <th className="px-4 py-2.5">Role</th>
                          <th className="px-4 py-2.5">Engine</th>
                          <th className="px-4 py-2.5">Status</th>
                          <th className="px-4 py-2.5 text-right">Actions</th>
                        </tr>
                      </thead>
                      <tbody className="divide-y divide-stone-100">
                        {attachedAgentNames.map((agentName) => {
                          const agent = agentsByName.get(agentName);
                          const st = agentStatusLabel(agent);
                          return (
                            <tr key={agentName}>
                              <td className="px-4 py-2.5 font-medium">
                                <Link
                                  to={`/agents/${namespace}/${agentName}`}
                                  className="text-primary-600 hover:text-primary-700 hover:underline"
                                >
                                  {agentName}
                                </Link>
                              </td>
                              <td className="px-4 py-2.5 text-stone-600 capitalize">
                                {agent?.role || 'worker'}
                              </td>
                              <td className="px-4 py-2.5 font-mono text-xs text-stone-600">
                                {agent ? (
                                  <>
                                    {engineDisplayName(agent.engine || 'opencode')}
                                    {agent.engineSource === 'default' && (
                                      <span className="text-stone-400 ml-1">(default)</span>
                                    )}
                                  </>
                                ) : '—'}
                              </td>
                              <td className="px-4 py-2.5">
                                <span className={`px-2 py-0.5 rounded-full text-xs font-medium ${st.className}`}>
                                  {st.label}
                                </span>
                              </td>
                              <td className="px-4 py-2.5 text-right">
                                <button
                                  type="button"
                                  disabled={detachAgentMutation.isPending}
                                  onClick={() => detachAgentMutation.mutate(agentName)}
                                  className="text-xs font-medium text-rose-600 hover:text-rose-700 disabled:opacity-40"
                                >
                                  Remove
                                </button>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                )}
              </div>

              {project.conditions && project.conditions.length > 0 && (
                <ConditionsSection conditions={project.conditions} />
              )}
            </div>
          ) : (
            <div className="max-w-4xl">
              <form onSubmit={handleSave} className="space-y-6">
                <ProjectSpecForm value={spec} onChange={setSpec} onDraftChange={setOpenDrafts} />

                {validationErrors.length > 0 && (
                  <div className="bg-red-50 border border-red-200 rounded-lg p-4 space-y-1">
                    {validationErrors.map((err, i) => (
                      <p key={i} className="text-red-700 text-sm">
                        {err}
                      </p>
                    ))}
                  </div>
                )}

                <div className="flex justify-end pt-2 border-t border-stone-100">
                  <button
                    type="submit"
                    disabled={updateMutation.isPending}
                    className="px-5 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 disabled:opacity-40 transition-colors"
                  >
                    {updateMutation.isPending ? 'Saving...' : 'Save'}
                  </button>
                </div>
              </form>
            </div>
          )}
        </div>
      </div>
    </div>
  );
};

export default ProjectDetailPage;
