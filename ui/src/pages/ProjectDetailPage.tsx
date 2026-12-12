import React, { useEffect, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import api, { Project, ProjectSpec } from '../api/client';
import Breadcrumbs from '../components/Breadcrumbs';
import { DetailSkeleton } from '../components/Skeleton';
import ConditionsSection from '../components/ConditionsSection';
import RawButton from '../components/RawButton';
import { resourceToYaml } from '../lib/yaml';
import { useToast } from '../contexts/ToastContext';
import ProjectSpecForm, {
  cleanProjectSpec,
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

export const ProjectDetailPage: React.FC = () => {
  const { namespace = 'default', name = '' } = useParams();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [activeTab, setActiveTab] = useState<'overview' | 'settings'>('overview');
  const [spec, setSpec] = useState<ProjectSpec>({});
  const [validationErrors, setValidationErrors] = useState<string[]>([]);

  const { data: project, isLoading, error } = useQuery({
    queryKey: ['project', namespace, name],
    queryFn: () => api.getProject(namespace, name),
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

  const handleSave = (e: React.FormEvent) => {
    e.preventDefault();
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
      <div className="bg-white dark:bg-stone-900 rounded-xl border-0 overflow-hidden shadow-card">
        <DetailSkeleton />
      </div>
    );
  }

  if (error) {
    return (
      <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-xl p-5">
        <p className="text-red-700 dark:text-red-300 text-sm">
          Error loading project: {(error as Error).message}
        </p>
      </div>
    );
  }

  if (!project) {
    return (
      <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-8 text-center text-stone-500 dark:text-stone-400">
        <p>Project "{name}" not found in namespace "{namespace}".</p>
      </div>
    );
  }

  const effectiveSpec = specFromProject(project);
  const repos = effectiveSpec.repos || [];
  const contexts = effectiveSpec.contexts || [];
  const skills = effectiveSpec.skills || [];
  const plugins = effectiveSpec.plugins || [];
  const credentials = effectiveSpec.credentials || [];
  const externalSecrets = effectiveSpec.externalSecrets || [];

  const tabClass = (active: boolean) =>
    `px-4 py-2 text-sm font-medium rounded-lg transition-colors ${
      active
        ? 'bg-primary-50 dark:bg-primary-900/30 text-primary-700 dark:text-primary-300'
        : 'text-stone-600 dark:text-stone-400 hover:bg-stone-100 dark:hover:bg-stone-800'
    }`;

  return (
    <div className="space-y-6 animate-fade-in">
      <Breadcrumbs
        items={[
          { label: 'Projects', to: '/projects' },
          { label: project.displayName || project.name },
        ]}
      />

      {/* Header */}
      <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
        <div>
          <div className="flex items-center gap-2.5">
            <h2 className="font-display text-2xl font-bold text-stone-900 dark:text-stone-100 tracking-tight">
              {project.displayName || project.name}
            </h2>
            <span
              className={`px-2.5 py-0.5 rounded-full text-xs font-medium ${
                project.valid
                  ? 'bg-emerald-50 dark:bg-emerald-900/30 text-emerald-700 dark:text-emerald-300'
                  : 'bg-amber-50 dark:bg-amber-900/30 text-amber-700 dark:text-amber-300'
              }`}
            >
              {project.valid ? 'Valid' : 'Pending'}
            </span>
          </div>
          <p className="mt-1 text-sm text-stone-500 dark:text-stone-400">
            {project.name} · {namespace}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => navigate('/projects')}
            className="px-3 py-2 text-xs font-medium text-stone-600 dark:text-stone-300 bg-stone-100 dark:bg-stone-800 hover:bg-stone-200 dark:hover:bg-stone-700 rounded-lg transition-colors"
          >
            Back to Projects
          </button>
          <button
            type="button"
            onClick={() => deleteMutation.mutate()}
            disabled={deleteMutation.isPending}
            className="px-3 py-2 text-xs font-medium text-rose-700 dark:text-rose-300 bg-rose-50 dark:bg-rose-900/30 hover:bg-rose-100 dark:hover:bg-rose-900/50 rounded-lg transition-colors disabled:opacity-50"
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

      {/* Tabs */}
      <div className="flex items-center gap-2 border-b border-stone-200 dark:border-stone-800 pb-3">
        <button
          type="button"
          onClick={() => setActiveTab('overview')}
          className={tabClass(activeTab === 'overview')}
        >
          Overview
        </button>
        <button
          type="button"
          onClick={() => setActiveTab('settings')}
          className={tabClass(activeTab === 'settings')}
        >
          Settings
        </button>
      </div>

      {activeTab === 'overview' ? (
        <div className="space-y-6">
          {/* Summary metrics */}
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-4">
            <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-4 border border-stone-100 dark:border-stone-800">
              <p className="text-xs text-stone-500 dark:text-stone-400">Repositories</p>
              <p className="font-display text-lg font-semibold text-stone-900 dark:text-stone-100">
                {repos.length}
              </p>
            </div>
            <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-4 border border-stone-100 dark:border-stone-800">
              <p className="text-xs text-stone-500 dark:text-stone-400">Attached Agents</p>
              <p className="font-display text-lg font-semibold text-stone-900 dark:text-stone-100">
                {project.agents?.length ?? 0}
              </p>
            </div>
            <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-4 border border-stone-100 dark:border-stone-800">
              <p className="text-xs text-stone-500 dark:text-stone-400">Contexts & Skills</p>
              <p className="font-display text-lg font-semibold text-stone-900 dark:text-stone-100">
                {contexts.length} / {skills.length}
              </p>
            </div>
            <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-4 border border-stone-100 dark:border-stone-800">
              <p className="text-xs text-stone-500 dark:text-stone-400">Credentials & Secrets</p>
              <p className="font-display text-lg font-semibold text-stone-900 dark:text-stone-100">
                {credentials.length} / {externalSecrets.length}
              </p>
            </div>
          </div>

          {project.description && (
            <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-5 border border-stone-100 dark:border-stone-800">
              <h3 className="font-display text-base font-semibold text-stone-800 dark:text-stone-100 mb-2">
                Description
              </h3>
              <p className="text-sm text-stone-600 dark:text-stone-300 whitespace-pre-wrap">
                {project.description}
              </p>
            </div>
          )}

          {/* Repositories */}
          <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-5 border border-stone-100 dark:border-stone-800">
            <h3 className="font-display text-base font-semibold text-stone-800 dark:text-stone-100 mb-3">
              Repositories
            </h3>
            {repos.length === 0 ? (
              <p className="text-sm text-stone-500 dark:text-stone-400">No repositories configured.</p>
            ) : (
              <ul className="divide-y divide-stone-100 dark:divide-stone-800">
                {repos.map((r) => (
                  <li key={r.name} className="py-3 flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <p className="text-sm font-medium text-stone-800 dark:text-stone-100">{r.name}</p>
                      <p className="text-xs font-mono text-stone-500 dark:text-stone-400">
                        {r.git.repository}
                      </p>
                      {r.description && (
                        <p className="text-xs text-stone-500 dark:text-stone-400 mt-0.5">{r.description}</p>
                      )}
                    </div>
                    <div className="flex items-center gap-2 text-xs">
                      {r.git.ref && (
                        <span className="px-2 py-0.5 rounded bg-stone-100 dark:bg-stone-800 text-stone-600 dark:text-stone-300 font-mono">
                          {r.git.ref}
                        </span>
                      )}
                      {r.git.secretRef?.name && (
                        <span className="px-2 py-0.5 rounded bg-indigo-50 dark:bg-indigo-900/30 text-indigo-700 dark:text-indigo-300">
                          secret: {r.git.secretRef.name}
                        </span>
                      )}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </div>

          {/* Contexts, Skills, Plugins */}
          {(contexts.length > 0 || skills.length > 0 || plugins.length > 0) && (
            <div className="grid grid-cols-1 md:grid-cols-3 gap-4">
              <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-5 border border-stone-100 dark:border-stone-800">
                <h3 className="font-display text-base font-semibold text-stone-800 dark:text-stone-100 mb-3">
                  Contexts
                </h3>
                {contexts.length === 0 ? (
                  <p className="text-sm text-stone-500 dark:text-stone-400">None</p>
                ) : (
                  <ul className="space-y-2 text-sm">
                    {contexts.map((c, i) => (
                      <li key={i} className="flex items-center justify-between">
                        <span className="text-stone-700 dark:text-stone-200">{c.name || `context-${i + 1}`}</span>
                        <span className="text-xs px-2 py-0.5 rounded bg-stone-100 dark:bg-stone-800 text-stone-600 dark:text-stone-300">
                          {c.type}
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>

              <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-5 border border-stone-100 dark:border-stone-800">
                <h3 className="font-display text-base font-semibold text-stone-800 dark:text-stone-100 mb-3">
                  Skills
                </h3>
                {skills.length === 0 ? (
                  <p className="text-sm text-stone-500 dark:text-stone-400">None</p>
                ) : (
                  <ul className="space-y-2 text-sm">
                    {skills.map((s) => (
                      <li key={s.name} className="text-stone-700 dark:text-stone-200">
                        <span className="font-medium">{s.name}</span>
                        {s.git?.ref && (
                          <span className="ml-2 text-xs font-mono text-stone-400">{s.git.ref}</span>
                        )}
                      </li>
                    ))}
                  </ul>
                )}
              </div>

              <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-5 border border-stone-100 dark:border-stone-800">
                <h3 className="font-display text-base font-semibold text-stone-800 dark:text-stone-100 mb-3">
                  Plugins
                </h3>
                {plugins.length === 0 ? (
                  <p className="text-sm text-stone-500 dark:text-stone-400">None</p>
                ) : (
                  <ul className="space-y-2 text-sm">
                    {plugins.map((p) => (
                      <li key={p.name} className="flex items-center justify-between">
                        <span className="font-mono text-xs text-stone-700 dark:text-stone-200">{p.name}</span>
                        <span className="text-xs px-2 py-0.5 rounded bg-stone-100 dark:bg-stone-800 text-stone-600 dark:text-stone-300">
                          {p.target || 'server'}
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </div>
          )}

          {/* Credentials, External Secrets & Hindsight */}
          {(credentials.length > 0 || externalSecrets.length > 0 || effectiveSpec.hindsight?.bank || project.hindsightBank) && (
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-5 border border-stone-100 dark:border-stone-800">
                <h3 className="font-display text-base font-semibold text-stone-800 dark:text-stone-100 mb-3">
                  Credentials & Secrets
                </h3>
                <ul className="space-y-2 text-sm">
                  {credentials.map((c) => (
                    <li key={c.name} className="flex items-center justify-between">
                      <span className="text-stone-700 dark:text-stone-200">{c.name}</span>
                      <span className="text-xs font-mono text-stone-500 dark:text-stone-400">
                        {c.secretRef.name}
                        {c.env ? ` → ${c.env}` : c.mountPath ? ` → ${c.mountPath}` : ''}
                      </span>
                    </li>
                  ))}
                  {externalSecrets.map((es) => (
                    <li key={es.name} className="flex items-center justify-between">
                      <span className="text-stone-700 dark:text-stone-200">{es.name} (ESO)</span>
                      <span className="text-xs font-mono text-stone-500 dark:text-stone-400">
                        {es.storeRef.kind || 'ClusterSecretStore'}/{es.storeRef.name}
                      </span>
                    </li>
                  ))}
                </ul>
              </div>

              <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-5 border border-stone-100 dark:border-stone-800">
                <h3 className="font-display text-base font-semibold text-stone-800 dark:text-stone-100 mb-3">
                  Hindsight Memory
                </h3>
                <dl className="space-y-2 text-sm">
                  <div className="flex justify-between">
                    <dt className="text-stone-500 dark:text-stone-400">Bank</dt>
                    <dd className="font-mono text-stone-800 dark:text-stone-200">
                      {effectiveSpec.hindsight?.bank || project.hindsightBank || 'Default'}
                    </dd>
                  </div>
                  <div className="flex justify-between">
                    <dt className="text-stone-500 dark:text-stone-400">Turn Sync</dt>
                    <dd className="text-stone-800 dark:text-stone-200">
                      {effectiveSpec.hindsight?.turnSync ? 'Enabled' : 'Disabled'}
                    </dd>
                  </div>
                </dl>
              </div>
            </div>
          )}

          {/* Attached Agents */}
          <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-5 border border-stone-100 dark:border-stone-800">
            <h3 className="font-display text-base font-semibold text-stone-800 dark:text-stone-100 mb-3">
              Attached Agents
            </h3>
            {(project.agents?.length ?? 0) === 0 ? (
              <p className="text-sm text-stone-500 dark:text-stone-400">No agents attached.</p>
            ) : (
              <div className="flex flex-wrap gap-2">
                {project.agents.map((agentName) => (
                  <Link
                    key={agentName}
                    to={`/agents/${namespace}/${agentName}`}
                    className="px-3 py-1.5 rounded-lg text-sm font-medium bg-stone-100 dark:bg-stone-800 text-stone-700 dark:text-stone-200 hover:text-primary-600 dark:hover:text-primary-400 transition-colors"
                  >
                    {agentName}
                  </Link>
                ))}
              </div>
            )}
          </div>

          {project.conditions && project.conditions.length > 0 && (
            <ConditionsSection conditions={project.conditions} />
          )}
        </div>
      ) : (
        <div className="bg-white dark:bg-stone-900 rounded-xl shadow-card p-6 border border-stone-100 dark:border-stone-800 max-w-4xl">
          <form onSubmit={handleSave} className="space-y-6">
            <ProjectSpecForm value={spec} onChange={setSpec} />

            {validationErrors.length > 0 && (
              <div className="bg-red-50 dark:bg-red-900/20 border border-red-200 dark:border-red-800 rounded-lg p-4 space-y-1">
                {validationErrors.map((err, i) => (
                  <p key={i} className="text-red-700 dark:text-red-300 text-sm">
                    {err}
                  </p>
                ))}
              </div>
            )}

            <div className="flex justify-end pt-2 border-t border-stone-100 dark:border-stone-800">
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
  );
};

export default ProjectDetailPage;
