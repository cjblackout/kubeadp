import React from 'react';
import { useQuery } from '@tanstack/react-query';
import api, { type DeletionPolicy, type StorageClassInfo } from '../api/client';
import Select, { type SelectOption } from './Select';

const labelClass = 'block text-sm font-medium text-stone-700 mb-1.5';
const monoInputClass =
  'w-full px-3 py-2 text-sm border border-stone-200 rounded-md bg-white text-stone-900 placeholder-stone-400 focus:outline-none focus:ring-2 focus:ring-stone-900/10 focus:border-stone-400 font-mono disabled:bg-stone-50 disabled:text-stone-500 disabled:cursor-not-allowed';

const DELETION_POLICY_OPTIONS: SelectOption[] = [
  { value: 'Delete', label: 'Delete' },
  { value: 'Retain', label: 'Retain' },
];

export interface StorageSectionProps {
  namespace: string;
  sessionsSize: string;
  onSessionsSizeChange: (value: string) => void;
  sessionsSizeInherited?: boolean;
  sessionsDeletionPolicy: DeletionPolicy;
  onSessionsDeletionPolicyChange: (value: DeletionPolicy) => void;
  sessionsDeletionPolicyInherited?: boolean;
  sessionsStorageClass: string;
  onSessionsStorageClassChange: (value: string) => void;
  sessionsStorageClassInherited?: boolean;
  workspaceSize: string;
  onWorkspaceSizeChange: (value: string) => void;
  workspaceSizeInherited?: boolean;
  workspaceDeletionPolicy: DeletionPolicy;
  onWorkspaceDeletionPolicyChange: (value: DeletionPolicy) => void;
  workspaceDeletionPolicyInherited?: boolean;
  workspaceStorageClass: string;
  onWorkspaceStorageClassChange: (value: string) => void;
  workspaceStorageClassInherited?: boolean;
  /** True when the volume PVCs already exist (edit mode on Agent). */
  volumesExist?: boolean;
}

interface VolumeBlockProps {
  idPrefix: 'sessions' | 'workspace';
  title: string;
  size: string;
  sizePlaceholder: string;
  sizeInherited?: boolean;
  onSizeChange: (value: string) => void;
  deletionPolicy: DeletionPolicy;
  deletionPolicyInherited?: boolean;
  onDeletionPolicyChange: (value: DeletionPolicy) => void;
  storageClass: string;
  storageClassInherited?: boolean;
  onStorageClassChange: (value: string) => void;
  storageClasses?: StorageClassInfo[];
  storageClassesError: Error | null;
  storageClassesLoading: boolean;
  readOnly: boolean;
}

function VolumeBlock({
  idPrefix,
  title,
  size,
  sizePlaceholder,
  sizeInherited = false,
  onSizeChange,
  deletionPolicy,
  deletionPolicyInherited = false,
  onDeletionPolicyChange,
  storageClass,
  storageClassInherited = false,
  onStorageClassChange,
  storageClasses,
  storageClassesError,
  storageClassesLoading,
  readOnly,
}: VolumeBlockProps) {
  const defaultClass = storageClasses?.find((sc) => sc.default);
  const storedClassMissing =
    !!storageClass &&
    !!storageClasses &&
    !storageClasses.some((sc) => sc.name === storageClass);

  const classOptions: SelectOption[] = [
    {
      value: '',
      label: defaultClass
        ? `Cluster Default (${defaultClass.name})`
        : 'Cluster Default',
    },
    ...(storageClasses ?? []).map((sc) => ({
      value: sc.name,
      label: sc.provisioner ? `${sc.name} (${sc.provisioner})` : sc.name,
    })),
  ];

  if (storedClassMissing) {
    classOptions.push({
      value: storageClass,
      label: `${storageClass} (Not Found)`,
    });
  }

  return (
    <div className="space-y-4 rounded-md border border-stone-200 p-4">
      <h4 className="text-sm font-medium text-stone-900">{title}</h4>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <div>
          <div className="flex items-center gap-2 mb-1.5">
            <label htmlFor={`storage-${idPrefix}-size`} className="block text-sm font-medium text-stone-700">
              Size
            </label>
            {sizeInherited && (
              <span className="text-xs text-stone-500">Inherited From Template</span>
            )}
          </div>
          <input
            id={`storage-${idPrefix}-size`}
            type="text"
            value={size}
            onChange={(e) => onSizeChange(e.target.value)}
            placeholder={sizePlaceholder}
            disabled={readOnly}
            readOnly={readOnly}
            className={monoInputClass}
          />
        </div>
        <div>
          <div className="flex items-center gap-2 mb-1.5">
            <label htmlFor={`storage-${idPrefix}-deletion-policy`} className="block text-sm font-medium text-stone-700">
              Deletion Policy
            </label>
            {deletionPolicyInherited && (
              <span className="text-xs text-stone-500">Inherited From Template</span>
            )}
          </div>
          <Select
            id={`storage-${idPrefix}-deletion-policy`}
            value={deletionPolicy}
            onChange={(v) => onDeletionPolicyChange(v as DeletionPolicy)}
            options={DELETION_POLICY_OPTIONS}
          />
        </div>
      </div>
      <div>
        <div className="flex items-center gap-2 mb-1.5">
          <label
            htmlFor={`storage-${idPrefix}-class`}
            className="block text-sm font-medium text-stone-700"
          >
            Storage Class
          </label>
          {storageClassInherited && (
            <span className="text-xs text-stone-500">Inherited From Template</span>
          )}
          {storedClassMissing && (
            <span className="inline-flex items-center px-2 py-0.5 rounded text-xs font-medium bg-amber-50 text-amber-800 border border-amber-200">
              Not Found
            </span>
          )}
        </div>
        {storageClassesError ? (
          <div className="space-y-1.5">
            <input
              id={`storage-${idPrefix}-class`}
              type="text"
              value={storageClass}
              onChange={(e) => onStorageClassChange(e.target.value)}
              placeholder="Cluster default"
              disabled={readOnly}
              readOnly={readOnly}
              className={monoInputClass}
            />
            <p className="text-xs text-red-600">
              Could not load storage classes: {storageClassesError.message}
            </p>
          </div>
        ) : (
          <Select
            id={`storage-${idPrefix}-class`}
            value={storageClass}
            onChange={onStorageClassChange}
            options={classOptions}
            disabled={readOnly || storageClassesLoading}
          />
        )}
      </div>
      {readOnly && (
        <p className="text-xs text-stone-500">
          Size and storage class cannot be changed after the volume is created.
        </p>
      )}
    </div>
  );
}

export function StorageSection({
  namespace,
  sessionsSize,
  onSessionsSizeChange,
  sessionsSizeInherited,
  sessionsDeletionPolicy,
  onSessionsDeletionPolicyChange,
  sessionsDeletionPolicyInherited,
  sessionsStorageClass,
  onSessionsStorageClassChange,
  sessionsStorageClassInherited,
  workspaceSize,
  onWorkspaceSizeChange,
  workspaceSizeInherited,
  workspaceDeletionPolicy,
  onWorkspaceDeletionPolicyChange,
  workspaceDeletionPolicyInherited,
  workspaceStorageClass,
  onWorkspaceStorageClassChange,
  workspaceStorageClassInherited,
  volumesExist = false,
}: StorageSectionProps) {
  const {
    data,
    error,
    isLoading,
  } = useQuery({
    queryKey: ['storageclasses', namespace],
    queryFn: () => api.listStorageClasses(namespace),
    enabled: !!namespace,
    staleTime: 60_000,
    retry: false,
  });

  const storageClassesError =
    error instanceof Error ? error : error ? new Error(String(error)) : null;

  return (
    <div className="space-y-4">
      <VolumeBlock
        idPrefix="sessions"
        title="Sessions"
        size={sessionsSize}
        sizePlaceholder="1Gi"
        sizeInherited={sessionsSizeInherited}
        onSizeChange={onSessionsSizeChange}
        deletionPolicy={sessionsDeletionPolicy}
        deletionPolicyInherited={sessionsDeletionPolicyInherited}
        onDeletionPolicyChange={onSessionsDeletionPolicyChange}
        storageClass={sessionsStorageClass}
        storageClassInherited={sessionsStorageClassInherited}
        onStorageClassChange={onSessionsStorageClassChange}
        storageClasses={data?.items}
        storageClassesError={storageClassesError}
        storageClassesLoading={isLoading}
        readOnly={volumesExist}
      />
      <VolumeBlock
        idPrefix="workspace"
        title="Workspace"
        size={workspaceSize}
        sizePlaceholder="10Gi"
        sizeInherited={workspaceSizeInherited}
        onSizeChange={onWorkspaceSizeChange}
        deletionPolicy={workspaceDeletionPolicy}
        deletionPolicyInherited={workspaceDeletionPolicyInherited}
        onDeletionPolicyChange={onWorkspaceDeletionPolicyChange}
        storageClass={workspaceStorageClass}
        storageClassInherited={workspaceStorageClassInherited}
        onStorageClassChange={onWorkspaceStorageClassChange}
        storageClasses={data?.items}
        storageClassesError={storageClassesError}
        storageClassesLoading={isLoading}
        readOnly={volumesExist}
      />
    </div>
  );
}
