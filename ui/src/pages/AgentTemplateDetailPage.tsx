import React from 'react';
import { useParams, Link } from 'react-router-dom';
import { useHashTab } from '../hooks/useHashTab';
import { useQuery } from '@tanstack/react-query';
import api, { formatHosts } from '../api/client';
import { EngineLabel } from '../components/EngineLabel';
import { templateScope } from '../utils/templates';
import Labels from '../components/Labels';
import AgentStatusBadge from '../components/AgentStatusBadge';
import ConditionsSection from '../components/ConditionsSection';
import CreateButton from '../components/CreateButton';
import ResourceDetailPage, { DetailGrid, type DetailTab } from '../components/ResourceDetailPage';

type TemplateTabId = 'overview' | 'agents';
const TAB_IDS: readonly TemplateTabId[] = ['overview', 'agents'];

function AgentTemplateDetailPage() {
  const { namespace = '', name = '' } = useParams<{ namespace: string; name: string }>();
  const [activeTab, handleTabChange] = useHashTab(TAB_IDS, 'overview');

  const { data: tmpl, isLoading, error } = useQuery({
    queryKey: ['agent-template', namespace, name],
    queryFn: () => api.getAgentTemplate(namespace, name),
    enabled: !!namespace && !!name,
  });

  const { data: agentsData } = useQuery({
    queryKey: ['template-agents', namespace, name],
    queryFn: () => api.listAgents(namespace, { labelSelector: `kubeadp.io/agent-template=${name}` }),
    enabled: !!namespace && !!name,
    refetchInterval: (query) => {
      const agents = query.state.data?.agents;
      if (agents?.some((a) => !a.serverStatus?.suspended && !a.serverStatus?.ready)) return 5000;
      return 15000;
    },
  });

  const referencingAgents = agentsData?.agents || [];

  const tabs: DetailTab<TemplateTabId>[] = [
    { id: 'overview', label: 'Overview' },
    {
      id: 'agents',
      label: 'Agents',
      badge:
        referencingAgents.length > 0 ? (
          <span className="text-[10px] px-1.5 py-0.5 rounded-full font-medium bg-stone-200 text-stone-700">
            {referencingAgents.length}
          </span>
        ) : undefined,
    },
  ];

  return (
    <ResourceDetailPage
      breadcrumbs={[{ label: 'Templates', to: '/templates' }, { label: name }]}
      isLoading={isLoading}
      notFound={!tmpl}
      error={error}
      errorResource="Template"
      notFoundDetail={`The agent template "${name}" in namespace "${namespace}" does not exist.`}
      backTo="/templates"
      backLabel="Templates"
      title={tmpl?.name}
      namespace={tmpl?.namespace}
      actions={
        tmpl && (
          <CreateButton items={[{ label: 'Agent', to: `/agents/create?template=${tmpl.namespace}/${tmpl.name}` }]} />
        )
      }
      rawAction={
        tmpl
          ? {
              queryKey: ['agent-template', namespace, name],
              loadYaml: () => api.getAgentTemplateYaml(namespace, name),
              resource: 'AgentTemplate',
              subtitle: `${namespace}/${name}`,
            }
          : undefined
      }
      editTo={tmpl ? `/templates/${tmpl.namespace}/${tmpl.name}/edit` : undefined}
      deleteAction={
        tmpl
          ? {
              title: 'Delete Template',
              message: `Are you sure you want to delete template "${name}"? This action cannot be undone.`,
              onDelete: () => api.deleteAgentTemplate(namespace, name),
              successMessage: `Template "${name}" deleted`,
              navigateTo: '/templates',
            }
          : undefined
      }
      tabs={tabs}
      activeTab={activeTab}
      onTabChange={handleTabChange}
    >
      {tmpl && activeTab === 'overview' && (
        <div className="px-6 py-5 space-y-6">
          {tmpl.labels && Object.keys(tmpl.labels).length > 0 && (
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Labels</h3>
              <Labels labels={tmpl.labels} />
            </div>
          )}

          <div>
            <h3 className="text-xs font-display font-semibold text-stone-500 mb-4">Configuration</h3>
            <DetailGrid
              fields={[
                { label: 'Engine', value: <span className="font-mono">{tmpl.engine ? <EngineLabel engine={tmpl.engine} /> : 'Default'}</span> },
                { label: 'Hosted Workloads', value: formatHosts(tmpl.hosts) },
                { label: 'Available To', value: templateScope(tmpl) },
                { label: 'Workspace Directory', value: <span className="font-mono">{tmpl.workspaceDir}</span>, hide: !tmpl.workspaceDir },
                {
                  label: 'Agent Settings',
                  span: 'full',
                  hide: !tmpl.worker || Object.keys(tmpl.worker).length === 0,
                  value: (
                    <pre className="text-xs text-stone-700 font-mono bg-stone-50 px-3 py-2 rounded-lg border border-stone-100 whitespace-pre-wrap">
                      {JSON.stringify(tmpl.worker, null, 2)}
                    </pre>
                  ),
                },
              ]}
            />
          </div>

          {tmpl.conditions && tmpl.conditions.length > 0 && (
            <ConditionsSection conditions={tmpl.conditions} />
          )}

          {tmpl.credentials && tmpl.credentials.length > 0 && (
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">
                Credentials ({tmpl.credentials.length})
              </h3>
              <div className="space-y-2">
                {tmpl.credentials.map((cred, idx) => (
                  <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                    <div className="flex items-center justify-between gap-3">
                      <span className="font-medium text-sm text-stone-800">{cred.name}</span>
                      <span className="text-xs text-stone-400 font-mono">{cred.secretRef}</span>
                    </div>
                    {(cred.env || cred.mountPath) && (
                      <div className="mt-1 text-xs text-stone-500 space-x-3">
                        {cred.env && <span>ENV: <span className="font-mono">{cred.env}</span></span>}
                        {cred.mountPath && <span>Mount: <span className="font-mono">{cred.mountPath}</span></span>}
                      </div>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}

          {tmpl.plugins && tmpl.plugins.length > 0 && (
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">
                Plugins ({tmpl.plugins.length})
              </h3>
              <div className="space-y-2">
                {tmpl.plugins.map((plugin, idx) => (
                  <div key={idx} className="bg-stone-50 rounded-lg p-3 border border-stone-100">
                    <div className="flex items-center justify-between gap-3">
                      <span className="font-medium text-sm text-stone-800 font-mono">{plugin.name}</span>
                      {plugin.target && (
                        <span className={`text-[11px] px-2 py-0.5 rounded-md border font-medium ${
                          plugin.target === 'tui'
                            ? 'bg-amber-50 text-amber-600 border-amber-200'
                            : 'bg-teal-50 text-teal-600 border-teal-200'
                        }`}>
                          {plugin.target}
                        </span>
                      )}
                    </div>
                    {plugin.options && Object.keys(plugin.options).length > 0 && (
                      <pre className="mt-2 text-[11px] text-stone-500 font-mono bg-stone-100 rounded p-2 overflow-x-auto">
                        {JSON.stringify(plugin.options, null, 2)}
                      </pre>
                    )}
                  </div>
                ))}
              </div>
            </div>
          )}

          {tmpl.config && Object.keys(tmpl.config).length > 0 && (
            <div>
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">OpenCode Config</h3>
              <pre className="text-xs text-stone-600 font-mono bg-stone-50 rounded-lg p-4 border border-stone-100 overflow-x-auto">
                {JSON.stringify(tmpl.config, null, 2)}
              </pre>
            </div>
          )}
        </div>
      )}

      {tmpl && activeTab === 'agents' && (
        <div className="px-6 py-5">
          {referencingAgents.length === 0 ? (
            <div className="text-center py-8">
              <p className="text-sm text-stone-400">No agents use this template.</p>
              <Link
                to={`/agents/create?template=${tmpl.namespace}/${tmpl.name}`}
                className="inline-flex items-center gap-1.5 mt-3 px-3 py-1.5 text-xs font-medium text-primary-600 bg-primary-50 rounded-lg hover:bg-primary-100 transition-colors"
              >
                New Agent from this Template
              </Link>
            </div>
          ) : (
            <div className="space-y-2">
              {referencingAgents.map((agent) => (
                <Link
                  key={`${agent.namespace}/${agent.name}`}
                  to={`/agents/${agent.namespace}/${agent.name}`}
                  className="flex items-center justify-between gap-3 bg-stone-50 rounded-lg p-3 border border-stone-100 hover:border-stone-300 transition-colors group"
                >
                  <div className="min-w-0">
                    <div>
                      <span className="text-sm font-medium text-stone-800 group-hover:text-stone-900 break-words">{agent.name}</span>
                      <span className="text-xs text-stone-400 ml-2">{agent.namespace}</span>
                    </div>
                    {agent.profile && (
                      <p className="text-xs text-stone-400 break-words sm:truncate mt-0.5">{agent.profile}</p>
                    )}
                  </div>
                  <AgentStatusBadge suspended={agent.serverStatus?.suspended} ready={agent.serverStatus?.ready} deleting={agent.serverStatus?.deleting} />
                </Link>
              ))}
            </div>
          )}
        </div>
      )}
    </ResourceDetailPage>
  );
}

export default AgentTemplateDetailPage;
