import React from 'react';
import { useHashTab } from '../hooks/useHashTab';
import { useQuery } from '@tanstack/react-query';
import api, { isNotFoundError } from '../api/client';
import Labels from '../components/Labels';
import Breadcrumbs from '../components/Breadcrumbs';
import CopyButton from '../components/CopyButton';
import { DetailSkeleton } from '../components/Skeleton';
import ConfigForm from '../components/ConfigForm';
import ConfigOverview from '../components/ConfigOverview';
import ResourceDetailPage, { type DetailTab } from '../components/ResourceDetailPage';

type ConfigTabId = 'overview' | 'settings';

const CONFIG_TABS: readonly DetailTab<ConfigTabId>[] = [
  { id: 'overview', label: 'Overview' },
  { id: 'settings', label: 'Settings' },
];

const CONFIG_TEMPLATE = `apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  cleanup:
    ttlSecondsAfterFinished: 3600
    maxRetainedJobs: 100`;

const TAB_IDS: readonly ConfigTabId[] = CONFIG_TABS.map((t) => t.id);

function ConfigPage() {
  const { data: config, isLoading, error } = useQuery({
    queryKey: ['config'],
    queryFn: () => api.getConfig(),
  });

  const [activeTab, handleTabChange] = useHashTab(TAB_IDS, 'overview');

  if (isLoading) return <DetailSkeleton />;

  if (!config) {
    const errorMessage = (error as Error)?.message || 'Not found';
    const isNotFound = isNotFoundError(error);
    return (
      <div className="animate-fade-in">
        <Breadcrumbs items={[{ label: 'Configuration' }]} />
        <div className="bg-amber-50 border border-amber-200 rounded-xl p-6">
          <h3 className="font-display text-base font-semibold text-amber-800 mb-2">
            {isNotFound ? 'No Configuration Found' : 'Error Loading Configuration'}
          </h3>
          <p className="text-sm text-amber-600">
            {isNotFound
              ? 'No KubeadpConfig resource exists. Create a cluster-scoped resource named "cluster" to configure cluster-wide settings.'
              : errorMessage}
          </p>
          {isNotFound && (
            <div className="mt-4">
              <div className="flex items-center justify-between gap-3 mb-2">
                <p className="text-xs font-medium text-amber-700">Example configuration:</p>
                <CopyButton text={CONFIG_TEMPLATE} label="Copy YAML template" />
              </div>
              <pre className="text-xs text-amber-700 bg-amber-100/50 rounded-lg p-4 font-mono overflow-x-auto">
{CONFIG_TEMPLATE}
              </pre>
              <p className="mt-3 text-xs text-amber-600">
                Run: <code className="bg-amber-100/50 px-1.5 py-0.5 rounded font-mono">kubectl apply -f config.yaml</code>
              </p>
            </div>
          )}
        </div>
      </div>
    );
  }

  return (
    <ResourceDetailPage
      breadcrumbs={[{ label: 'Configuration' }]}
      title="Cluster Configuration"
      subHeader={<p className="text-xs text-stone-400 mt-0.5">Cluster-wide settings</p>}
      actions={
        <span className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium whitespace-nowrap border bg-red-50 text-red-600 border-red-200">
          Cluster-scoped
        </span>
      }
      rawAction={{
        queryKey: ['config'],
        loadYaml: () => api.getConfigYaml(),
        resource: 'KubeadpConfig',
        subtitle: 'cluster',
      }}
      tabs={CONFIG_TABS}
      activeTab={activeTab}
      onTabChange={handleTabChange}
    >
      {activeTab === 'overview' && (
        <>
          <ConfigOverview spec={config.rawSpec ?? {}} />
          {config.labels && Object.keys(config.labels).length > 0 && (
            <div className="px-6 pb-5">
              <h3 className="text-xs font-display font-semibold text-stone-500 mb-2">Labels</h3>
              <Labels labels={config.labels} />
            </div>
          )}
        </>
      )}

      {activeTab === 'settings' && (
        <div className="p-6">
          <ConfigForm
            initial={config}
            onSuccess={() => handleTabChange('overview')}
            onCancel={() => handleTabChange('overview')}
          />
        </div>
      )}
    </ResourceDetailPage>
  );
}

export default ConfigPage;
