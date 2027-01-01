// Copyright Contributors to the kubeadp project

import React from 'react';
import api, { isNotFoundError, type ConfigResponse } from '../../api/client';
import Labels from '../../components/Labels';
import CopyButton from '../../components/CopyButton';
import ConfigForm from '../../components/ConfigForm';
import ConfigOverview from '../../components/ConfigOverview';
import { iconGear, iconGrid } from './icons';
import type { ResourceDetailKindSpec } from './types';

const CONFIG_TEMPLATE = `apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  cleanup:
    ttlSecondsAfterFinished: 3600
    maxRetainedJobs: 100`;

export const configKind: ResourceDetailKindSpec<ConfigResponse> = {
  id: 'config',
  label: 'Configuration',
  noun: 'configuration',
  title: 'Configuration',
  subtitle: 'Cluster-wide settings.',
  filterPlaceholder: '',
  defaultSort: ['name', 'asc'],
  queryKey: 'config',
  useList: () => ({ rows: [], isLoading: false, error: null, onRetry: () => {} }),
  columns: () => [],
  getRowKey: (it) => it.name,
  getName: (it) => it.name,
  deleteOne: () => Promise.resolve(),
  empty: { icon: null, title: '', description: '' },
  form: {
    renderCreate: () => null,
  },
  detail: {
    fixed: true,
    queryKey: () => ['config'],
    load: () => api.getConfig(),
    enabled: () => true,
    getName: () => 'cluster',
    getDisplayName: () => 'Cluster Configuration',
    status: () => (
      <span className="inline-flex items-center gap-1.5 px-3 py-1 rounded-lg text-xs font-medium whitespace-nowrap border bg-red-50 text-red-600 border-red-200">
        Cluster-scoped
      </span>
    ),
    badges: () => [
      <span key="subtitle" className="text-xs text-stone-400">
        Cluster-wide settings
      </span>,
    ],
    breadcrumbs: () => [{ label: 'Configuration' }],
    backTo: '/config',
    backLabel: 'Configuration',
    notFoundResource: 'KubeadpConfig',
    notFoundDetail: () => 'No KubeadpConfig resource exists.',
    renderNotFound: (ctx, error) => {
      const isNotFound = isNotFoundError(error);
      const title = isNotFound ? 'No Configuration Found' : 'Error Loading Configuration';
      return (
        <div className="bg-amber-50 border border-amber-200 rounded-xl p-6">
          <h3 className="font-display text-base font-semibold text-amber-800 mb-2">{title}</h3>
          <p className="text-sm text-amber-600">
            {isNotFound
              ? 'No KubeadpConfig resource exists. Create a cluster-scoped resource named "cluster" to configure cluster-wide settings.'
              : (error as Error)?.message || 'Not found'}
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
                Run:{' '}
                <code className="bg-amber-100/50 px-1.5 py-0.5 rounded font-mono">
                  kubectl apply -f config.yaml
                </code>
              </p>
            </div>
          )}
        </div>
      );
    },
    raw: {
      queryKey: () => ['config'],
      loadYaml: () => api.getConfigYaml(),
      resource: 'KubeadpConfig',
      subtitle: () => 'cluster',
    },
    tabs: [
      {
        id: 'overview',
        label: 'Overview',
        icon: iconGrid(),
        render: ({ item }) => (
          <>
            <ConfigOverview spec={item.rawSpec ?? {}} />
            {item.labels && Object.keys(item.labels).length > 0 && (
              <div>
                <h3 className="text-xs font-display font-semibold text-stone-500 mb-2">Labels</h3>
                <Labels labels={item.labels} />
              </div>
            )}
          </>
        ),
      },
      {
        id: 'settings',
        label: 'Settings',
        icon: iconGear(),
        render: ({ item, setActiveTab }) => (
          <div className="p-6">
            <ConfigForm
              initial={item}
              onSuccess={() => setActiveTab('overview')}
              onCancel={() => setActiveTab('overview')}
            />
          </div>
        ),
      },
    ],
    renderOverview: ({ item }) => (
      <>
        <ConfigOverview spec={item.rawSpec ?? {}} />
        {item.labels && Object.keys(item.labels).length > 0 && (
          <div>
            <h3 className="text-xs font-display font-semibold text-stone-500 mb-2">Labels</h3>
            <Labels labels={item.labels} />
          </div>
        )}
      </>
    ),
  },
};
