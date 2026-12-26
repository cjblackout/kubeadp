import React, { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useLocation } from 'react-router-dom';
import api, { isNotFoundError } from '../api/client';
import Labels from '../components/Labels';
import Breadcrumbs from '../components/Breadcrumbs';
import RawButton from '../components/RawButton';
import CopyButton from '../components/CopyButton';
import { DetailSkeleton } from '../components/Skeleton';
import ConfigForm from '../components/ConfigForm';
import ConfigOverview from '../components/ConfigOverview';

type ConfigTabId = 'overview' | 'settings';

const CONFIG_TABS: { id: ConfigTabId; label: string; icon: React.ReactNode }[] = [
  {
    id: 'overview',
    label: 'Overview',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <rect x="3" y="3" width="7" height="7" rx="1" />
        <rect x="14" y="3" width="7" height="7" rx="1" />
        <rect x="3" y="14" width="7" height="7" rx="1" />
        <rect x="14" y="14" width="7" height="7" rx="1" />
      </svg>
    ),
  },
  {
    id: 'settings',
    label: 'Settings',
    icon: (
      <svg className="w-3.5 h-3.5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
        <circle cx="12" cy="12" r="3" />
        <path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />
      </svg>
    ),
  },
];

const CONFIG_TEMPLATE = `apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  cleanup:
    ttlSecondsAfterFinished: 3600
    maxRetainedJobs: 100`;

function ConfigPage() {
  const location = useLocation();
  const { data: config, isLoading, error } = useQuery({
    queryKey: ['config'],
    queryFn: () => api.getConfig(),
  });

  const hashTab = location.hash.replace('#', '') as ConfigTabId;
  const initialTab: ConfigTabId = ['overview', 'settings'].includes(hashTab) ? hashTab : 'overview';
  const [activeTab, setActiveTab] = useState<ConfigTabId>(initialTab);

  const handleTabChange = (tab: ConfigTabId) => {
    setActiveTab(tab);
    window.history.replaceState(null, '', `${location.pathname}#${tab}`);
  };

  if (isLoading) {
    return <DetailSkeleton />;
  }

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
              ? 'No KubeadpConfig resource exists yet. Create a cluster-scoped resource named "cluster" to configure system-wide settings.'
              : errorMessage}
          </p>
          {isNotFound && (
            <div className="mt-4">
              <div className="flex items-center justify-between gap-3 mb-2">
                <p className="text-xs font-medium text-amber-700">Apply this YAML to get started:</p>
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
    <div className="animate-fade-in">
      <Breadcrumbs items={[{ label: 'Configuration' }]} />

      <div className="bg-white rounded-xl border-0 overflow-hidden shadow-card">
        {/* Header */}
        <div className="px-6 py-5 border-b border-stone-100">
          <div className="flex flex-wrap items-start justify-between gap-3">
            <div className="min-w-0 flex-1">
              <h2 className="font-display text-xl font-bold text-stone-900">Cluster Configuration</h2>
              <p className="text-xs text-stone-400 mt-0.5">System-wide settings for kubeadp</p>
            </div>
            <div className="flex flex-wrap items-center gap-2 w-full sm:w-auto sm:shrink-0">
              <span className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium whitespace-nowrap border bg-red-50 text-red-600 border-red-200">
                Cluster-scoped
              </span>
              <RawButton
                queryKey={['config']}
                loadYaml={() => api.getConfigYaml()}
                resource="KubeadpConfig"
                subtitle="cluster"
              />
            </div>
          </div>
        </div>

        {/* Tab Bar */}
        <div className="tabbar">
          <nav className="tabbar-nav" aria-label="Tabs">
            {CONFIG_TABS.map((tab) => {
              const isActive = activeTab === tab.id;
              return (
                <button
                  key={tab.id}
                  onClick={() => handleTabChange(tab.id)}
                  className={`tab ${
                    isActive
                      ? 'tab-active'
                      : 'tab-idle'
                  }`}
                >
                  <span className={isActive ? 'text-primary-600' : 'text-stone-400'}>{tab.icon}</span>
                  {tab.label}
                </button>
              );
            })}
          </nav>
        </div>

        {/* Overview Tab */}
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
      </div>
    </div>
  );
}

export default ConfigPage;
