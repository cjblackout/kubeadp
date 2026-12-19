import React, { useMemo, useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, { ConfigResponse } from '../api/client';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Select from './Select';

export interface ConfigFormProps {
  initial: ConfigResponse;
  onSuccess?: () => void;
  onCancel: () => void;
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 dark:text-stone-400 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 dark:border-stone-700 bg-white dark:bg-stone-900 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 dark:text-stone-200 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

export default function ConfigForm({ initial, onSuccess, onCancel }: ConfigFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const [ttlSecondsAfterFinished, setTtlSecondsAfterFinished] = useState(
    initial.cleanup?.ttlSecondsAfterFinished != null
      ? String(initial.cleanup.ttlSecondsAfterFinished)
      : '',
  );
  const [maxRetainedJobs, setMaxRetainedJobs] = useState(
    initial.cleanup?.maxRetainedJobs != null ? String(initial.cleanup.maxRetainedJobs) : '',
  );
  const [systemImage, setSystemImage] = useState(initial.systemImage?.image || '');
  const [imagePullPolicy, setImagePullPolicy] = useState(
    initial.systemImage?.imagePullPolicy || '',
  );

  const mutation = useMutation({
    mutationFn: (payload: Record<string, unknown>) => api.updateConfig(payload),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['config'] });
      addToast('Cluster configuration updated successfully', 'success');
      onSuccess?.();
    },
    onError: (err: Error) => {
      addToast(`Failed to update configuration: ${err.message}`, 'error');
    },
  });

  const changes = useMemo(() => {
    const list: string[] = [];
    const initTtl =
      initial.cleanup?.ttlSecondsAfterFinished != null
        ? String(initial.cleanup.ttlSecondsAfterFinished)
        : '';
    if (initTtl !== ttlSecondsAfterFinished) {
      list.push(
        `cleanup.ttlSecondsAfterFinished: ${initTtl || '(none)'} -> ${ttlSecondsAfterFinished || '(none)'}`,
      );
    }
    const initMax =
      initial.cleanup?.maxRetainedJobs != null ? String(initial.cleanup.maxRetainedJobs) : '';
    if (initMax !== maxRetainedJobs) {
      list.push(
        `cleanup.maxRetainedJobs: ${initMax || '(none)'} -> ${maxRetainedJobs || '(none)'}`,
      );
    }
    if ((initial.systemImage?.image || '') !== systemImage) {
      list.push(
        `systemImage.image: ${initial.systemImage?.image || '(default)'} -> ${systemImage || '(default)'}`,
      );
    }
    if ((initial.systemImage?.imagePullPolicy || '') !== imagePullPolicy) {
      list.push(
        `systemImage.imagePullPolicy: ${initial.systemImage?.imagePullPolicy || '(default)'} -> ${imagePullPolicy || '(default)'}`,
      );
    }
    return list;
  }, [initial, ttlSecondsAfterFinished, maxRetainedJobs, systemImage, imagePullPolicy]);

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const cleanup: Record<string, number> = {};
    if (ttlSecondsAfterFinished.trim()) {
      const parsed = parseInt(ttlSecondsAfterFinished, 10);
      if (!Number.isNaN(parsed)) cleanup.ttlSecondsAfterFinished = parsed;
    }
    if (maxRetainedJobs.trim()) {
      const parsed = parseInt(maxRetainedJobs, 10);
      if (!Number.isNaN(parsed)) cleanup.maxRetainedJobs = parsed;
    }

    const sysImg: Record<string, string> = {};
    if (systemImage.trim()) sysImg.image = systemImage.trim();
    if (imagePullPolicy) sysImg.imagePullPolicy = imagePullPolicy;

    const payload: Record<string, unknown> = {
      ...(Object.keys(cleanup).length > 0 ? { cleanup } : {}),
      ...(Object.keys(sysImg).length > 0 ? { systemImage: sysImg } : {}),
    };

    mutation.mutate(payload);
  };

  const sections: FormSectionConfig[] = [
    {
      id: 'section-cleanup',
      title: 'Cleanup Policy',
      description: 'Automatic job retention and TTL limits per namespace.',
      render: () => (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div>
            <label htmlFor="ttlSecondsAfterFinished" className={labelClass}>
              TTL Seconds After Finished
            </label>
            <input
              type="number"
              id="ttlSecondsAfterFinished"
              min={0}
              value={ttlSecondsAfterFinished}
              onChange={(e) => setTtlSecondsAfterFinished(e.target.value)}
              placeholder="e.g. 3600"
              className={inputClass}
            />
          </div>
          <div>
            <label htmlFor="maxRetainedJobs" className={labelClass}>
              Max Retained Jobs
            </label>
            <input
              type="number"
              id="maxRetainedJobs"
              min={1}
              value={maxRetainedJobs}
              onChange={(e) => setMaxRetainedJobs(e.target.value)}
              placeholder="e.g. 100"
              className={inputClass}
            />
          </div>
        </div>
      ),
    },
    {
      id: 'section-images',
      title: 'System Images',
      description: 'Override default operator system image and pull policy.',
      render: () => (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <div>
            <label htmlFor="systemImage" className={labelClass}>
              System Image
            </label>
            <input
              type="text"
              id="systemImage"
              value={systemImage}
              onChange={(e) => setSystemImage(e.target.value)}
              placeholder="Default operator image"
              className={monoInputClass}
            />
          </div>
          <div>
            <label htmlFor="systemImagePullPolicy" className={labelClass}>
              System Image Pull Policy
            </label>
            <Select
              id="systemImagePullPolicy"
              value={imagePullPolicy}
              onChange={setImagePullPolicy}
              options={[
                { value: '', label: 'Default' },
                { value: 'Always', label: 'Always' },
                { value: 'IfNotPresent', label: 'IfNotPresent' },
                { value: 'Never', label: 'Never' },
              ]}
            />
          </div>
        </div>
      ),
    },
  ];

  return (
    <FormShell
      kind="config"
      mode="edit"
      title="Edit Cluster Configuration"
      subtitle="Update system-wide KubeadpConfig settings (cluster singleton)."
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel="Save Changes"
      isSubmitting={mutation.isPending}
      isDirty={changes.length > 0}
      changes={changes}
      compact
    />
  );
}
