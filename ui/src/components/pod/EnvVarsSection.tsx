import React, { useMemo } from 'react';
import Select from '../Select';
import Checkbox from '../Checkbox';
import ReferencePicker from '../ReferencePicker';
import StructuredField from './StructuredField';
import type { K8sEnvVar } from './types';
import {
  podButtonDangerClass,
  podButtonSecondaryClass,
  podCardClass,
  podErrorClass,
  podHelpClass,
  podLabelClass,
  podMonoInputClass,
} from './styles';

export interface EnvVarsSectionProps {
  value: K8sEnvVar[] | undefined;
  onChange: (next: K8sEnvVar[] | undefined) => void;
  namespace?: string;
  schemaKind: 'Agent' | 'AgentTemplate';
  schemaPath?: readonly string[];
  label?: string;
  description?: string;
  disabled?: boolean;
}

type EnvSourceMode = 'value' | 'secret' | 'configMap' | 'field' | 'other';

function detectMode(env: K8sEnvVar): EnvSourceMode {
  const vf = env.valueFrom;
  if (!vf) return 'value';
  if (vf.secretKeyRef !== undefined) return 'secret';
  if (vf.configMapKeyRef !== undefined) return 'configMap';
  if (vf.fieldRef !== undefined) return 'field';
  return 'other';
}

const SOURCE_OPTIONS = [
  { value: 'value', label: 'Value' },
  { value: 'secret', label: 'Secret Key' },
  { value: 'configMap', label: 'Config Map Key' },
  { value: 'field', label: 'Field Reference' },
  { value: 'other', label: 'Other Source' },
];

const COMMON_FIELD_PATHS = [
  { value: 'metadata.name', label: 'metadata.name' },
  { value: 'metadata.namespace', label: 'metadata.namespace' },
  { value: 'metadata.uid', label: 'metadata.uid' },
  { value: 'spec.nodeName', label: 'spec.nodeName' },
  { value: 'spec.serviceAccountName', label: 'spec.serviceAccountName' },
  { value: 'status.hostIP', label: 'status.hostIP' },
  { value: 'status.podIP', label: 'status.podIP' },
];

export default function EnvVarsSection({
  value,
  onChange,
  namespace,
  schemaKind,
  schemaPath = ['podSpec', 'extraEnv', '[]', 'valueFrom'],
  label = 'Environment Variables',
  description = 'Inject values, Secret keys, Config Map keys, or pod fields into containers.',
  disabled = false,
}: EnvVarsSectionProps) {
  const items = value || [];

  const duplicateNames = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of items) {
      const n = item.name.trim();
      if (!n) continue;
      counts.set(n, (counts.get(n) || 0) + 1);
    }
    return new Set(Array.from(counts.entries()).filter(([, c]) => c > 1).map(([k]) => k));
  }, [items]);

  const update = (next: K8sEnvVar[]) => {
    onChange(next.length > 0 ? next : undefined);
  };

  const patchItem = (idx: number, nextItem: K8sEnvVar) => {
    update(items.map((it, i) => (i === idx ? nextItem : it)));
  };

  const switchMode = (idx: number, mode: EnvSourceMode) => {
    const base: K8sEnvVar = { name: items[idx].name };
    switch (mode) {
      case 'value':
        base.value = '';
        break;
      case 'secret':
        base.valueFrom = { secretKeyRef: { name: '', key: '' } };
        break;
      case 'configMap':
        base.valueFrom = { configMapKeyRef: { name: '', key: '' } };
        break;
      case 'field':
        base.valueFrom = { fieldRef: { fieldPath: 'metadata.name' } };
        break;
      case 'other':
        base.valueFrom = {};
        break;
    }
    patchItem(idx, base);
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
            onClick={() => update([...items, { name: '', value: '' }])}
          >
            Add Variable
          </button>
        )}
      </div>

      {items.length === 0 ? (
        <p className="text-xs text-stone-400">No environment variables configured.</p>
      ) : (
        <div className="space-y-3">
          {items.map((env, idx) => {
            const mode = detectMode(env);
            const isDup = duplicateNames.has(env.name.trim());
            return (
              <div key={idx} className={podCardClass}>
                <div className="grid grid-cols-1 sm:grid-cols-[1fr_180px_auto] gap-3 items-end">
                  <div>
                    <label className={podLabelClass}>Name</label>
                    <input
                      type="text"
                      value={env.name}
                      disabled={disabled}
                      placeholder="MY_ENV_VAR"
                      onChange={(e) => patchItem(idx, { ...env, name: e.target.value })}
                      className={podMonoInputClass}
                    />
                  </div>
                  <div>
                    <label className={podLabelClass}>Source</label>
                    <Select
                      value={mode}
                      onChange={(next) => switchMode(idx, next as EnvSourceMode)}
                      options={SOURCE_OPTIONS}
                      size="sm"
                      disabled={disabled}
                      aria-label={`Variable ${idx + 1} Source`}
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

                {isDup && (
                  <p className={podErrorClass}>
                    Duplicate variable name &ldquo;{env.name.trim()}&rdquo;.
                  </p>
                )}

                {mode === 'value' && (
                  <div>
                    <label className={podLabelClass}>Value</label>
                    <input
                      type="text"
                      value={env.value ?? ''}
                      disabled={disabled}
                      placeholder="Enter value"
                      onChange={(e) => patchItem(idx, { ...env, value: e.target.value })}
                      className={podMonoInputClass}
                    />
                  </div>
                )}

                {mode === 'secret' && (
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div>
                      <label className={podLabelClass}>Secret</label>
                      <ReferencePicker
                        kind="secret"
                        namespace={namespace}
                        value={env.valueFrom?.secretKeyRef?.name || ''}
                        onChange={(name) =>
                          patchItem(idx, {
                            ...env,
                            valueFrom: {
                              ...env.valueFrom,
                              secretKeyRef: { ...env.valueFrom?.secretKeyRef, name },
                            },
                          })
                        }
                        allowCustom
                        size="sm"
                        disabled={disabled}
                      />
                    </div>
                    <div>
                      <label className={podLabelClass}>Key</label>
                      <input
                        type="text"
                        value={env.valueFrom?.secretKeyRef?.key || ''}
                        disabled={disabled}
                        placeholder="token"
                        onChange={(e) =>
                          patchItem(idx, {
                            ...env,
                            valueFrom: {
                              ...env.valueFrom,
                              secretKeyRef: { ...env.valueFrom?.secretKeyRef, key: e.target.value },
                            },
                          })
                        }
                        className={podMonoInputClass}
                      />
                    </div>
                    <div className="sm:col-span-2">
                      <Checkbox
                        label="Optional"
                        description="Allow the container to start if this Secret or key is missing."
                        checked={Boolean(env.valueFrom?.secretKeyRef?.optional)}
                        disabled={disabled}
                        onChange={(checked) =>
                          patchItem(idx, {
                            ...env,
                            valueFrom: {
                              ...env.valueFrom,
                              secretKeyRef: {
                                ...env.valueFrom?.secretKeyRef,
                                optional: checked || undefined,
                              },
                            },
                          })
                        }
                      />
                    </div>
                  </div>
                )}

                {mode === 'configMap' && (
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div>
                      <label className={podLabelClass}>Config Map</label>
                      <ReferencePicker
                        kind="configmap"
                        namespace={namespace}
                        value={env.valueFrom?.configMapKeyRef?.name || ''}
                        onChange={(name) =>
                          patchItem(idx, {
                            ...env,
                            valueFrom: {
                              ...env.valueFrom,
                              configMapKeyRef: { ...env.valueFrom?.configMapKeyRef, name },
                            },
                          })
                        }
                        allowCustom
                        size="sm"
                        disabled={disabled}
                      />
                    </div>
                    <div>
                      <label className={podLabelClass}>Key</label>
                      <input
                        type="text"
                        value={env.valueFrom?.configMapKeyRef?.key || ''}
                        disabled={disabled}
                        placeholder="config.yaml"
                        onChange={(e) =>
                          patchItem(idx, {
                            ...env,
                            valueFrom: {
                              ...env.valueFrom,
                              configMapKeyRef: { ...env.valueFrom?.configMapKeyRef, key: e.target.value },
                            },
                          })
                        }
                        className={podMonoInputClass}
                      />
                    </div>
                    <div className="sm:col-span-2">
                      <Checkbox
                        label="Optional"
                        description="Allow the container to start if this Config Map or key is missing."
                        checked={Boolean(env.valueFrom?.configMapKeyRef?.optional)}
                        disabled={disabled}
                        onChange={(checked) =>
                          patchItem(idx, {
                            ...env,
                            valueFrom: {
                              ...env.valueFrom,
                              configMapKeyRef: {
                                ...env.valueFrom?.configMapKeyRef,
                                optional: checked || undefined,
                              },
                            },
                          })
                        }
                      />
                    </div>
                  </div>
                )}

                {mode === 'field' && (
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div>
                      <label className={podLabelClass}>Field Path</label>
                      <Select
                        value={
                          COMMON_FIELD_PATHS.some((p) => p.value === env.valueFrom?.fieldRef?.fieldPath)
                            ? env.valueFrom?.fieldRef?.fieldPath || ''
                            : '__custom__'
                        }
                        onChange={(v) => {
                          if (v === '__custom__') return;
                          patchItem(idx, {
                            ...env,
                            valueFrom: {
                              ...env.valueFrom,
                              fieldRef: { ...env.valueFrom?.fieldRef, fieldPath: v },
                            },
                          });
                        }}
                        options={[...COMMON_FIELD_PATHS, { value: '__custom__', label: 'Custom...' }]}
                        size="sm"
                        disabled={disabled}
                        aria-label="Field Path Preset"
                      />
                    </div>
                    <div>
                      <label className={podLabelClass}>Custom Field Path</label>
                      <input
                        type="text"
                        value={env.valueFrom?.fieldRef?.fieldPath || ''}
                        disabled={disabled}
                        placeholder="metadata.labels['app']"
                        onChange={(e) =>
                          patchItem(idx, {
                            ...env,
                            valueFrom: {
                              ...env.valueFrom,
                              fieldRef: { ...env.valueFrom?.fieldRef, fieldPath: e.target.value },
                            },
                          })
                        }
                        className={podMonoInputClass}
                      />
                    </div>
                  </div>
                )}

                {mode === 'other' && (
                  <StructuredField
                    label="Value From"
                    description="Configure resource field, file key, or other Kubernetes env source."
                    schemaKind={schemaKind}
                    schemaPath={schemaPath}
                    value={env.valueFrom}
                    onChange={(nextVf) =>
                      patchItem(idx, {
                        ...env,
                        valueFrom: (nextVf as K8sEnvVar['valueFrom']) ?? {},
                      })
                    }
                    example={`resourceFieldRef:\n  resource: limits.memory\n  divisor: 1Mi`}
                    minHeight="84px"
                    disabled={disabled}
                  />
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
