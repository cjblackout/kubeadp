import { useQuery } from '@tanstack/react-query';
import api, { type CreatePersistenceConfig, type DeletionPolicy, type StorageClassInfo } from '../api/client';
import { filled, text } from '../forms/spec';
import { monoInputClass } from '../lib/formStyles';
import FormField from './FormField';
import Select, { type SelectOption } from './Select';

type VolumeKey = 'sessions' | 'workspace';

const POLICIES: { value: DeletionPolicy; label: string }[] = [
  { value: 'Delete', label: 'Delete the volume' },
  { value: 'Retain', label: 'Keep the volume' },
];

const VOLUMES: { key: VolumeKey; title: string; description: string; size: string }[] = [
  { key: 'sessions', title: 'Conversations', description: 'Home of the engine: sign-in, conversations and logs.', size: '1Gi' },
  { key: 'workspace', title: 'Workspace', description: 'Repositories and the worktrees of jobs.', size: '10Gi' },
];

/**
 * The persistence of the spec. A policy is written when the user or the stored
 * object set one, and for a new object without a template (`writeDefaults`).
 */
export function persistenceToSpec(
  value: CreatePersistenceConfig | undefined,
  writeDefaults: boolean,
): CreatePersistenceConfig | undefined {
  const volume = (key: VolumeKey) => {
    const v = value?.[key];
    return filled({
      ...v,
      deletionPolicy: v?.deletionPolicy ?? value?.deletionPolicy ?? (writeDefaults ? 'Delete' : undefined),
      size: text(v?.size ?? ''),
      storageClassName: text(v?.storageClassName ?? ''),
    });
  };
  return filled({ ...value, deletionPolicy: undefined, sessions: volume('sessions'), workspace: volume('workspace') });
}

export interface StorageSectionProps {
  namespace: string;
  value: CreatePersistenceConfig;
  /** The persistence of the template; it applies where the agent sets nothing. */
  inherited?: CreatePersistenceConfig;
  onChange: (next: CreatePersistenceConfig) => void;
  /** The volumes already exist: size and storage class are fixed. */
  volumesExist?: boolean;
}

function classOptions(classes: StorageClassInfo[] | undefined, current: string): SelectOption[] {
  const standard = classes?.find((sc) => sc.default);
  const known = !classes || !current || classes.some((sc) => sc.name === current);
  return [
    { value: '', label: standard ? `Cluster Default (${standard.name})` : 'Cluster Default' },
    ...(classes ?? []).map((sc) => ({
      value: sc.name,
      label: sc.provisioner ? `${sc.name} (${sc.provisioner})` : sc.name,
    })),
    ...(known ? [] : [{ value: current, label: `${current} (Not Found)` }]),
  ];
}

/** Size, storage class and fate of the two volumes of an agent. */
export function StorageSection({ namespace, value, inherited, onChange, volumesExist = false }: StorageSectionProps) {
  const { data, error, isLoading } = useQuery({
    queryKey: ['storageclasses', namespace],
    queryFn: () => api.listStorageClasses(namespace),
    enabled: !!namespace,
    staleTime: 60_000,
    retry: false,
  });

  return (
    <div className="space-y-6">
      {VOLUMES.map(({ key, title, description, size }) => {
        const own = value[key] ?? {};
        const above = inherited?.[key] ?? {};
        const set = (part: typeof own) => onChange({ ...value, [key]: { ...own, ...part } });
        const policy =
          own.deletionPolicy ?? value.deletionPolicy ?? above.deletionPolicy ?? inherited?.deletionPolicy ?? 'Delete';
        const policyInherited =
          !own.deletionPolicy && !value.deletionPolicy && !!(above.deletionPolicy ?? inherited?.deletionPolicy);
        const storageClass = own.storageClassName ?? above.storageClassName ?? '';
        const fromTemplate = (is: boolean) => (is ? 'From the template.' : undefined);
        const fixed = volumesExist ? 'Fixed after creation.' : undefined;
        return (
          <fieldset key={key} className="space-y-3">
            <legend className="text-sm font-medium text-stone-800">{title}</legend>
            <p className="!mt-0 text-xs text-stone-500">{description}</p>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
              <FormField
                id={`storage-${key}-size`}
                label="Size"
                hint={fixed ?? fromTemplate(own.size === undefined && !!above.size) ?? 'For example 10Gi.'}
              >
                <input
                  id={`storage-${key}-size`}
                  type="text"
                  value={own.size ?? above.size ?? ''}
                  onChange={(e) => set({ size: e.target.value })}
                  placeholder={size}
                  disabled={volumesExist}
                  className={monoInputClass}
                />
              </FormField>
              <FormField
                id={`storage-${key}-class`}
                label="Storage Class"
                error={error ? `The storage classes could not be loaded: ${error.message}` : undefined}
                hint={fixed ?? fromTemplate(own.storageClassName === undefined && !!above.storageClassName)}
              >
                {error ? (
                  <input
                    id={`storage-${key}-class`}
                    type="text"
                    value={storageClass}
                    onChange={(e) => set({ storageClassName: e.target.value })}
                    placeholder="Cluster default"
                    disabled={volumesExist}
                    className={monoInputClass}
                  />
                ) : (
                  <Select
                    id={`storage-${key}-class`}
                    value={storageClass}
                    onChange={(storageClassName) => set({ storageClassName })}
                    options={classOptions(data?.items, storageClass)}
                    disabled={volumesExist || isLoading}
                  />
                )}
              </FormField>
              <FormField
                id={`storage-${key}-deletion-policy`}
                label="When the Agent Is Deleted"
                hint={fromTemplate(policyInherited)}
              >
                <Select
                  id={`storage-${key}-deletion-policy`}
                  value={policy}
                  onChange={(v) => set({ deletionPolicy: v as DeletionPolicy })}
                  options={POLICIES}
                />
              </FormField>
            </div>
          </fieldset>
        );
      })}
    </div>
  );
}
