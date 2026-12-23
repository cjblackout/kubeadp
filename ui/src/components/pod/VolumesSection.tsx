import React from 'react';
import Select from '../Select';
import Checkbox from '../Checkbox';
import ReferencePicker from '../ReferencePicker';
import KeyValueRows from './KeyValueRows';
import StructuredField from './StructuredField';
import {
  COMMON_VOLUME_TYPES,
  VOLUME_TYPE_LABELS,
  detectVolumeType,
  type CommonVolumeType,
  type K8sVolume,
  type K8sVolumeMount,
} from './types';
import {
  podButtonDangerClass,
  podButtonSecondaryClass,
  podCardClass,
  podHelpClass,
  podLabelClass,
  podMonoInputClass,
} from './styles';

export interface VolumeMountsEditorProps {
  mounts: K8sVolumeMount[] | undefined;
  onChange: (next: K8sVolumeMount[] | undefined) => void;
  declaredVolumeNames?: string[];
  label?: string;
  description?: string;
  disabled?: boolean;
}

const MOUNT_PROPAGATION_OPTIONS = [
  { value: '', label: 'None (default)' },
  { value: 'None', label: 'None' },
  { value: 'HostToContainer', label: 'Host to Container' },
  { value: 'Bidirectional', label: 'Bidirectional' },
];

const RECURSIVE_RO_OPTIONS = [
  { value: '', label: 'Default' },
  { value: 'Disabled', label: 'Disabled' },
  { value: 'Enabled', label: 'Enabled' },
  { value: 'IfPossible', label: 'If Possible' },
];

export function VolumeMountsEditor({
  mounts,
  onChange,
  declaredVolumeNames = [],
  label = 'Volume Mounts',
  description = 'Mount declared volumes into container paths.',
  disabled = false,
}: VolumeMountsEditorProps) {
  const items = mounts || [];

  const update = (next: K8sVolumeMount[]) => {
    onChange(next.length > 0 ? next : undefined);
  };

  const patchMount = (idx: number, next: K8sVolumeMount) => {
    update(items.map((it, i) => (i === idx ? next : it)));
  };

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <span className={podLabelClass}>{label}</span>
          {description && <p className={podHelpClass}>{description}</p>}
        </div>
        {!disabled && (
          <button
            type="button"
            className={podButtonSecondaryClass}
            onClick={() => update([...items, { name: declaredVolumeNames[0] || '', mountPath: '' }])}
          >
            Add Mount
          </button>
        )}
      </div>

      {items.length === 0 ? (
        <p className="text-xs text-stone-400">No volume mounts configured.</p>
      ) : (
        <div className="space-y-3">
          {items.map((mount, idx) => (
            <div key={idx} className={podCardClass}>
              <div className="grid grid-cols-1 sm:grid-cols-[1fr_1fr_auto] gap-3 items-end">
                <div>
                  <label className={podLabelClass}>Volume Name</label>
                  {declaredVolumeNames.length > 0 ? (
                    <Select
                      value={declaredVolumeNames.includes(mount.name) ? mount.name : '__custom__'}
                      onChange={(v) => {
                        if (v === '__custom__') return;
                        patchMount(idx, { ...mount, name: v });
                      }}
                      options={[
                        ...declaredVolumeNames.map((n) => ({ value: n, label: n })),
                        { value: '__custom__', label: mount.name || 'Custom...' },
                      ]}
                      size="sm"
                      disabled={disabled}
                      aria-label={`Mount ${idx + 1} Volume Name`}
                    />
                  ) : (
                    <input
                      type="text"
                      value={mount.name}
                      disabled={disabled}
                      placeholder="shared-data"
                      onChange={(e) => patchMount(idx, { ...mount, name: e.target.value })}
                      className={podMonoInputClass}
                    />
                  )}
                </div>
                <div>
                  <label className={podLabelClass}>Mount Path</label>
                  <input
                    type="text"
                    value={mount.mountPath}
                    disabled={disabled}
                    placeholder="/mnt/data"
                    onChange={(e) => patchMount(idx, { ...mount, mountPath: e.target.value })}
                    className={podMonoInputClass}
                  />
                </div>
                {!disabled && (
                  <button
                    type="button"
                    className={podButtonDangerClass}
                    onClick={() => update(items.filter((_, i) => i !== idx))}
                  >
                    Remove
                  </button>
                )}
              </div>

              <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
                <div>
                  <label className={podLabelClass}>Sub Path</label>
                  <input
                    type="text"
                    value={mount.subPath || ''}
                    disabled={disabled}
                    placeholder="Optional"
                    onChange={(e) =>
                      patchMount(idx, { ...mount, subPath: e.target.value || undefined })
                    }
                    className={podMonoInputClass}
                  />
                </div>
                <div>
                  <label className={podLabelClass}>Sub Path Expression</label>
                  <input
                    type="text"
                    value={mount.subPathExpr || ''}
                    disabled={disabled}
                    placeholder="Optional"
                    onChange={(e) =>
                      patchMount(idx, { ...mount, subPathExpr: e.target.value || undefined })
                    }
                    className={podMonoInputClass}
                  />
                </div>
                <div>
                  <label className={podLabelClass}>Mount Propagation</label>
                  <Select
                    value={mount.mountPropagation || ''}
                    onChange={(v) =>
                      patchMount(idx, { ...mount, mountPropagation: v || undefined })
                    }
                    options={MOUNT_PROPAGATION_OPTIONS}
                    size="sm"
                    disabled={disabled}
                    aria-label="Mount Propagation"
                  />
                </div>
                <div>
                  <label className={podLabelClass}>Recursive Read-Only</label>
                  <Select
                    value={mount.recursiveReadOnly || ''}
                    onChange={(v) =>
                      patchMount(idx, { ...mount, recursiveReadOnly: v || undefined })
                    }
                    options={RECURSIVE_RO_OPTIONS}
                    size="sm"
                    disabled={disabled}
                    aria-label="Recursive Read-Only"
                  />
                </div>
              </div>

              <Checkbox
                label="Read-Only"
                description="Prevent the container from writing to this mount."
                checked={Boolean(mount.readOnly)}
                disabled={disabled}
                onChange={(checked) =>
                  patchMount(idx, { ...mount, readOnly: checked || undefined })
                }
              />
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

export interface VolumesSectionProps {
  volumes: K8sVolume[] | undefined;
  mounts: K8sVolumeMount[] | undefined;
  onVolumesChange: (next: K8sVolume[] | undefined) => void;
  onMountsChange: (next: K8sVolumeMount[] | undefined) => void;
  namespace?: string;
  schemaKind: 'Agent' | 'AgentTemplate';
  disabled?: boolean;
}

const VOLUME_TYPE_OPTIONS = [
  ...COMMON_VOLUME_TYPES.map((t) => ({ value: t, label: VOLUME_TYPE_LABELS[t] })),
  { value: 'other', label: 'Other Volume Type' },
];

const HOST_PATH_TYPES = [
  { value: '', label: 'Default (none)' },
  { value: 'DirectoryOrCreate', label: 'Directory or Create' },
  { value: 'Directory', label: 'Directory' },
  { value: 'FileOrCreate', label: 'File or Create' },
  { value: 'File', label: 'File' },
  { value: 'Socket', label: 'Socket' },
  { value: 'CharDevice', label: 'Char Device' },
  { value: 'BlockDevice', label: 'Block Device' },
];

function createEmptyVolumeSource(type: CommonVolumeType): Partial<K8sVolume> {
  switch (type) {
    case 'secret':
      return { secret: { secretName: '' } };
    case 'configMap':
      return { configMap: { name: '' } };
    case 'emptyDir':
      return { emptyDir: {} };
    case 'persistentVolumeClaim':
      return { persistentVolumeClaim: { claimName: '' } };
    case 'hostPath':
      return { hostPath: { path: '' } };
    case 'nfs':
      return { nfs: { server: '', path: '' } };
    case 'csi':
      return { csi: { driver: '' } };
    case 'projected':
      return { projected: { sources: [] } };
  }
}

export default function VolumesSection({
  volumes,
  mounts,
  onVolumesChange,
  onMountsChange,
  namespace,
  schemaKind,
  disabled = false,
}: VolumesSectionProps) {
  const items = volumes || [];

  const update = (next: K8sVolume[]) => {
    onVolumesChange(next.length > 0 ? next : undefined);
  };

  const patchVolume = (idx: number, next: K8sVolume) => {
    update(items.map((it, i) => (i === idx ? next : it)));
  };

  const switchVolumeType = (idx: number, type: CommonVolumeType | 'other') => {
    const name = items[idx].name;
    if (type === 'other') {
      patchVolume(idx, { name });
      return;
    }
    patchVolume(idx, { name, ...createEmptyVolumeSource(type) } as K8sVolume);
  };

  const declaredNames = items.map((v) => v.name).filter(Boolean);

  return (
    <div className="space-y-6">
      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <span className={podLabelClass}>Volumes</span>
            <p className={podHelpClass}>
              Add Secrets, Config Maps, Empty Directories, Persistent Volume Claims, Host Paths, NFS, CSI, Projected, or other Kubernetes volume types.
            </p>
          </div>
          {!disabled && (
            <button
              type="button"
              className={podButtonSecondaryClass}
              onClick={() => update([...items, { name: '', emptyDir: {} }])}
            >
              Add Volume
            </button>
          )}
        </div>

        {items.length === 0 ? (
          <p className="text-xs text-stone-400">No extra volumes configured.</p>
        ) : (
          <div className="space-y-3">
            {items.map((vol, idx) => {
              const vType = detectVolumeType(vol);
              return (
                <div key={idx} className={podCardClass}>
                  <div className="grid grid-cols-1 sm:grid-cols-[1fr_220px_auto] gap-3 items-end">
                    <div>
                      <label className={podLabelClass}>Volume Name</label>
                      <input
                        type="text"
                        value={vol.name}
                        disabled={disabled}
                        placeholder="shared-skills"
                        onChange={(e) => patchVolume(idx, { ...vol, name: e.target.value })}
                        className={podMonoInputClass}
                      />
                    </div>
                    <div>
                      <label className={podLabelClass}>Type</label>
                      <Select
                        value={vType}
                        onChange={(next) => switchVolumeType(idx, next as CommonVolumeType | 'other')}
                        options={VOLUME_TYPE_OPTIONS}
                        size="sm"
                        disabled={disabled}
                        aria-label={`Volume ${idx + 1} Type`}
                      />
                    </div>
                    {!disabled && (
                      <button
                        type="button"
                        className={podButtonDangerClass}
                        onClick={() => update(items.filter((_, i) => i !== idx))}
                      >
                        Remove
                      </button>
                    )}
                  </div>

                  {vType === 'secret' && (
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div>
                        <label className={podLabelClass}>Secret</label>
                        <ReferencePicker
                          kind="secret"
                          namespace={namespace}
                          value={vol.secret?.secretName || ''}
                          onChange={(secretName) =>
                            patchVolume(idx, { ...vol, secret: { ...vol.secret, secretName } })
                          }
                          allowCustom
                          size="sm"
                          disabled={disabled}
                        />
                      </div>
                      <div>
                        <label className={podLabelClass}>Default Mode</label>
                        <input
                          type="number"
                          value={vol.secret?.defaultMode ?? ''}
                          disabled={disabled}
                          placeholder="420 (0644)"
                          onChange={(e) =>
                            patchVolume(idx, {
                              ...vol,
                              secret: {
                                ...vol.secret,
                                defaultMode: e.target.value ? Number(e.target.value) : undefined,
                              },
                            })
                          }
                          className={podMonoInputClass}
                        />
                      </div>
                      <div className="sm:col-span-2">
                        <Checkbox
                          label="Optional"
                          checked={Boolean(vol.secret?.optional)}
                          disabled={disabled}
                          onChange={(checked) =>
                            patchVolume(idx, {
                              ...vol,
                              secret: { ...vol.secret, optional: checked || undefined },
                            })
                          }
                        />
                      </div>
                    </div>
                  )}

                  {vType === 'configMap' && (
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div>
                        <label className={podLabelClass}>Config Map</label>
                        <ReferencePicker
                          kind="configmap"
                          namespace={namespace}
                          value={vol.configMap?.name || ''}
                          onChange={(name) =>
                            patchVolume(idx, { ...vol, configMap: { ...vol.configMap, name } })
                          }
                          allowCustom
                          size="sm"
                          disabled={disabled}
                        />
                      </div>
                      <div>
                        <label className={podLabelClass}>Default Mode</label>
                        <input
                          type="number"
                          value={vol.configMap?.defaultMode ?? ''}
                          disabled={disabled}
                          placeholder="420 (0644)"
                          onChange={(e) =>
                            patchVolume(idx, {
                              ...vol,
                              configMap: {
                                ...vol.configMap,
                                defaultMode: e.target.value ? Number(e.target.value) : undefined,
                              },
                            })
                          }
                          className={podMonoInputClass}
                        />
                      </div>
                      <div className="sm:col-span-2">
                        <Checkbox
                          label="Optional"
                          checked={Boolean(vol.configMap?.optional)}
                          disabled={disabled}
                          onChange={(checked) =>
                            patchVolume(idx, {
                              ...vol,
                              configMap: { ...vol.configMap, optional: checked || undefined },
                            })
                          }
                        />
                      </div>
                    </div>
                  )}

                  {vType === 'emptyDir' && (
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div>
                        <label className={podLabelClass}>Medium</label>
                        <Select
                          value={vol.emptyDir?.medium || ''}
                          onChange={(medium) =>
                            patchVolume(idx, {
                              ...vol,
                              emptyDir: { ...vol.emptyDir, medium: medium || undefined },
                            })
                          }
                          options={[
                            { value: '', label: 'Disk (default)' },
                            { value: 'Memory', label: 'Memory' },
                          ]}
                          size="sm"
                          disabled={disabled}
                          aria-label="Empty Directory Medium"
                        />
                      </div>
                      <div>
                        <label className={podLabelClass}>Size Limit</label>
                        <input
                          type="text"
                          value={vol.emptyDir?.sizeLimit || ''}
                          disabled={disabled}
                          placeholder="1Gi"
                          onChange={(e) =>
                            patchVolume(idx, {
                              ...vol,
                              emptyDir: { ...vol.emptyDir, sizeLimit: e.target.value || undefined },
                            })
                          }
                          className={podMonoInputClass}
                        />
                      </div>
                    </div>
                  )}

                  {vType === 'persistentVolumeClaim' && (
                    <div className="space-y-3">
                      <div>
                        <label className={podLabelClass}>Persistent Volume Claim</label>
                        <ReferencePicker
                          kind="pvc"
                          namespace={namespace}
                          value={vol.persistentVolumeClaim?.claimName || ''}
                          onChange={(claimName) =>
                            patchVolume(idx, {
                              ...vol,
                              persistentVolumeClaim: { ...vol.persistentVolumeClaim, claimName },
                            })
                          }
                          allowCustom
                          size="sm"
                          disabled={disabled}
                        />
                      </div>
                      <Checkbox
                        label="Read-Only"
                        checked={Boolean(vol.persistentVolumeClaim?.readOnly)}
                        disabled={disabled}
                        onChange={(checked) =>
                          patchVolume(idx, {
                            ...vol,
                            persistentVolumeClaim: {
                              ...vol.persistentVolumeClaim,
                              readOnly: checked || undefined,
                            },
                          })
                        }
                      />
                    </div>
                  )}

                  {vType === 'hostPath' && (
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div>
                        <label className={podLabelClass}>Path</label>
                        <input
                          type="text"
                          value={vol.hostPath?.path || ''}
                          disabled={disabled}
                          placeholder="/var/run/docker.sock"
                          onChange={(e) =>
                            patchVolume(idx, {
                              ...vol,
                              hostPath: { ...vol.hostPath, path: e.target.value },
                            })
                          }
                          className={podMonoInputClass}
                        />
                      </div>
                      <div>
                        <label className={podLabelClass}>Host Path Type</label>
                        <Select
                          value={vol.hostPath?.type || ''}
                          onChange={(type) =>
                            patchVolume(idx, {
                              ...vol,
                              hostPath: { ...vol.hostPath, type: type || undefined },
                            })
                          }
                          options={HOST_PATH_TYPES}
                          size="sm"
                          disabled={disabled}
                          aria-label="Host Path Type"
                        />
                      </div>
                    </div>
                  )}

                  {vType === 'nfs' && (
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                      <div>
                        <label className={podLabelClass}>Server</label>
                        <input
                          type="text"
                          value={vol.nfs?.server || ''}
                          disabled={disabled}
                          placeholder="nfs.example.com"
                          onChange={(e) =>
                            patchVolume(idx, {
                              ...vol,
                              nfs: { ...vol.nfs, server: e.target.value },
                            })
                          }
                          className={podMonoInputClass}
                        />
                      </div>
                      <div>
                        <label className={podLabelClass}>Path</label>
                        <input
                          type="text"
                          value={vol.nfs?.path || ''}
                          disabled={disabled}
                          placeholder="/exports/skills"
                          onChange={(e) =>
                            patchVolume(idx, {
                              ...vol,
                              nfs: { ...vol.nfs, path: e.target.value },
                            })
                          }
                          className={podMonoInputClass}
                        />
                      </div>
                      <div className="sm:col-span-2">
                        <Checkbox
                          label="Read-Only"
                          checked={Boolean(vol.nfs?.readOnly)}
                          disabled={disabled}
                          onChange={(checked) =>
                            patchVolume(idx, {
                              ...vol,
                              nfs: { ...vol.nfs, readOnly: checked || undefined },
                            })
                          }
                        />
                      </div>
                    </div>
                  )}

                  {vType === 'csi' && (
                    <div className="space-y-3">
                      <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                        <div>
                          <label className={podLabelClass}>Driver</label>
                          <input
                            type="text"
                            value={vol.csi?.driver || ''}
                            disabled={disabled}
                            placeholder="csi.example.com"
                            onChange={(e) =>
                              patchVolume(idx, {
                                ...vol,
                                csi: { ...vol.csi, driver: e.target.value },
                              })
                            }
                            className={podMonoInputClass}
                          />
                        </div>
                        <div>
                          <label className={podLabelClass}>File System Type</label>
                          <input
                            type="text"
                            value={vol.csi?.fsType || ''}
                            disabled={disabled}
                            placeholder="ext4"
                            onChange={(e) =>
                              patchVolume(idx, {
                                ...vol,
                                csi: { ...vol.csi, fsType: e.target.value || undefined },
                              })
                            }
                            className={podMonoInputClass}
                          />
                        </div>
                      </div>
                      <div>
                        <label className={podLabelClass}>Node Publish Secret</label>
                        <ReferencePicker
                          kind="secret"
                          namespace={namespace}
                          value={vol.csi?.nodePublishSecretRef?.name || ''}
                          onChange={(name) =>
                            patchVolume(idx, {
                              ...vol,
                              csi: {
                                ...vol.csi,
                                nodePublishSecretRef: name ? { name } : undefined,
                              },
                            })
                          }
                          includeEmpty
                          allowCustom
                          size="sm"
                          disabled={disabled}
                        />
                      </div>
                      <KeyValueRows
                        label="Volume Attributes"
                        value={vol.csi?.volumeAttributes}
                        onChange={(volumeAttributes) =>
                          patchVolume(idx, {
                            ...vol,
                            csi: { ...vol.csi, volumeAttributes },
                          })
                        }
                        addLabel="Add Attribute"
                        disabled={disabled}
                      />
                      <Checkbox
                        label="Read-Only"
                        checked={Boolean(vol.csi?.readOnly)}
                        disabled={disabled}
                        onChange={(checked) =>
                          patchVolume(idx, {
                            ...vol,
                            csi: { ...vol.csi, readOnly: checked || undefined },
                          })
                        }
                      />
                    </div>
                  )}

                  {vType === 'projected' && (
                    <div className="space-y-3">
                      <div>
                        <label className={podLabelClass}>Default Mode</label>
                        <input
                          type="number"
                          value={vol.projected?.defaultMode ?? ''}
                          disabled={disabled}
                          placeholder="420 (0644)"
                          onChange={(e) =>
                            patchVolume(idx, {
                              ...vol,
                              projected: {
                                ...vol.projected,
                                defaultMode: e.target.value ? Number(e.target.value) : undefined,
                              },
                            })
                          }
                          className={podMonoInputClass}
                        />
                      </div>
                      <StructuredField
                        label="Projected Sources"
                        description="List of projected volume sources such as Config Maps, Secrets, downward API, or service account tokens."
                        schemaKind={schemaKind}
                        schemaPath={['podSpec', 'extraVolumes', '[]', 'projected', 'sources']}
                        value={vol.projected?.sources}
                        onChange={(nextSources) =>
                          patchVolume(idx, {
                            ...vol,
                            projected: {
                              ...vol.projected,
                              sources: Array.isArray(nextSources) ? (nextSources as Record<string, unknown>[]) : [],
                            },
                          })
                        }
                        example={`- configMap:\n    name: app-config\n- secret:\n    name: app-secret`}
                        minHeight="100px"
                        disabled={disabled}
                      />
                    </div>
                  )}

                  {vType === 'other' && (
                    <StructuredField
                      label="Volume Specification"
                      description="Configure any Kubernetes volume source (for example downward API, ephemeral, or storage provider volumes)."
                      schemaKind={schemaKind}
                      schemaPath={['podSpec', 'extraVolumes', '[]']}
                      value={vol}
                      onChange={(nextVol) => {
                        if (nextVol && typeof nextVol === 'object') {
                          patchVolume(idx, {
                            ...(nextVol as K8sVolume),
                            name: (nextVol as K8sVolume).name ?? vol.name,
                          });
                        }
                      }}
                      example={`name: ${vol.name || 'pod-info'}\ndownwardAPI:\n  items:\n    - path: labels\n      fieldRef:\n        fieldPath: metadata.labels`}
                      minHeight="120px"
                      disabled={disabled}
                    />
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      <div className="border-t border-stone-200 pt-4">
        <VolumeMountsEditor
          mounts={mounts}
          onChange={onMountsChange}
          declaredVolumeNames={declaredNames}
          disabled={disabled}
        />
      </div>
    </div>
  );
}
