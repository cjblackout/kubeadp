import React from 'react';
import Select from '../Select';
import ReferencePicker from '../ReferencePicker';
import KeyValueRows from './KeyValueRows';
import StructuredField from './StructuredField';
import type { K8sPodScheduling, K8sToleration } from './types';
import {
  podButtonDangerClass,
  podButtonSecondaryClass,
  podCardClass,
  podHelpClass,
  podLabelClass,
  podMonoInputClass,
} from './styles';

export interface SchedulingSectionProps {
  scheduling: K8sPodScheduling | undefined;
  runtimeClassName: string | undefined;
  onSchedulingChange: (next: K8sPodScheduling | undefined) => void;
  onRuntimeClassChange: (next: string | undefined) => void;
  namespace?: string;
  schemaKind: 'Agent' | 'AgentTemplate';
  disabled?: boolean;
}

const OPERATOR_OPTIONS = [
  { value: 'Equal', label: 'Equal' },
  { value: 'Exists', label: 'Exists' },
];

const EFFECT_OPTIONS = [
  { value: '', label: 'Any' },
  { value: 'NoSchedule', label: 'No Schedule' },
  { value: 'PreferNoSchedule', label: 'Prefer No Schedule' },
  { value: 'NoExecute', label: 'No Execute' },
];

function pruneScheduling(s: K8sPodScheduling): K8sPodScheduling | undefined {
  const next: K8sPodScheduling = { ...s };
  if (next.nodeSelector && Object.keys(next.nodeSelector).length === 0) delete next.nodeSelector;
  if (next.tolerations && next.tolerations.length === 0) delete next.tolerations;
  if (next.affinity && Object.keys(next.affinity).length === 0) delete next.affinity;
  return Object.keys(next).length > 0 ? next : undefined;
}

export default function SchedulingSection({
  scheduling,
  runtimeClassName,
  onSchedulingChange,
  onRuntimeClassChange,
  namespace,
  schemaKind,
  disabled = false,
}: SchedulingSectionProps) {
  const tolerations = scheduling?.tolerations || [];

  const updateScheduling = (patch: Partial<K8sPodScheduling>) => {
    const merged: K8sPodScheduling = { ...(scheduling || {}), ...patch };
    onSchedulingChange(pruneScheduling(merged));
  };

  const patchToleration = (idx: number, next: K8sToleration) => {
    updateScheduling({
      tolerations: tolerations.map((t, i) => (i === idx ? next : t)),
    });
  };

  return (
    <div className="space-y-5">
      <div>
        <label htmlFor="pod-runtime-class" className={podLabelClass}>
          Runtime Class
        </label>
        <p className={podHelpClass}>
          Select a container runtime class such as gVisor or Kata for stronger isolation.
        </p>
        <div className="mt-1.5 max-w-md">
          <ReferencePicker
            id="pod-runtime-class"
            kind="runtimeClass"
            namespace={namespace}
            value={runtimeClassName || ''}
            onChange={(v) => onRuntimeClassChange(v || undefined)}
            includeEmpty
            emptyOptionLabel="Cluster default"
            allowCustom
            size="sm"
            disabled={disabled}
          />
        </div>
      </div>

      <KeyValueRows
        label="Node Selector"
        description="Schedule agent pods only on nodes with all listed labels."
        value={scheduling?.nodeSelector}
        onChange={(nodeSelector) => updateScheduling({ nodeSelector })}
        keyPlaceholder="kubernetes.io/os"
        valuePlaceholder="linux"
        addLabel="Add Label"
        disabled={disabled}
      />

      <div className="space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <span className={podLabelClass}>Tolerations</span>
            <p className={podHelpClass}>
              Allow pods to schedule on nodes carrying matching taints.
            </p>
          </div>
          {!disabled && (
            <button
              type="button"
              className={podButtonSecondaryClass}
              onClick={() =>
                updateScheduling({
                  tolerations: [...tolerations, { key: '', operator: 'Equal', effect: 'NoSchedule' }],
                })
              }
            >
              Add Toleration
            </button>
          )}
        </div>

        {tolerations.length === 0 ? (
          <p className="text-xs text-stone-400">No tolerations configured.</p>
        ) : (
          <div className="space-y-3">
            {tolerations.map((tol, idx) => (
              <div key={idx} className={podCardClass}>
                <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-[1fr_120px_1fr_160px_auto] gap-3 items-end">
                  <div>
                    <label className={podLabelClass}>Key</label>
                    <input
                      type="text"
                      value={tol.key || ''}
                      disabled={disabled}
                      placeholder="dedicated"
                      onChange={(e) =>
                        patchToleration(idx, { ...tol, key: e.target.value || undefined })
                      }
                      className={podMonoInputClass}
                    />
                  </div>
                  <div>
                    <label className={podLabelClass}>Operator</label>
                    <Select
                      value={tol.operator || 'Equal'}
                      onChange={(operator) =>
                        patchToleration(idx, {
                          ...tol,
                          operator,
                          value: operator === 'Exists' ? undefined : tol.value,
                        })
                      }
                      options={OPERATOR_OPTIONS}
                      size="sm"
                      disabled={disabled}
                      aria-label={`Toleration ${idx + 1} Operator`}
                    />
                  </div>
                  <div>
                    <label className={podLabelClass}>Value</label>
                    <input
                      type="text"
                      value={tol.value || ''}
                      disabled={disabled || tol.operator === 'Exists'}
                      placeholder={tol.operator === 'Exists' ? 'Unused for Exists' : 'ai-workload'}
                      onChange={(e) =>
                        patchToleration(idx, { ...tol, value: e.target.value || undefined })
                      }
                      className={podMonoInputClass}
                    />
                  </div>
                  <div>
                    <label className={podLabelClass}>Effect</label>
                    <Select
                      value={tol.effect || ''}
                      onChange={(effect) =>
                        patchToleration(idx, { ...tol, effect: effect || undefined })
                      }
                      options={EFFECT_OPTIONS}
                      size="sm"
                      disabled={disabled}
                      aria-label={`Toleration ${idx + 1} Effect`}
                    />
                  </div>
                  {!disabled && (
                    <button
                      type="button"
                      className={podButtonDangerClass}
                      onClick={() =>
                        updateScheduling({ tolerations: tolerations.filter((_, i) => i !== idx) })
                      }
                    >
                      Remove
                    </button>
                  )}
                </div>

                {tol.effect === 'NoExecute' && (
                  <div className="max-w-xs">
                    <label className={podLabelClass}>Toleration Seconds</label>
                    <input
                      type="number"
                      min="0"
                      value={tol.tolerationSeconds ?? ''}
                      disabled={disabled}
                      placeholder="Unlimited"
                      onChange={(e) =>
                        patchToleration(idx, {
                          ...tol,
                          tolerationSeconds: e.target.value ? Number(e.target.value) : undefined,
                        })
                      }
                      className={podMonoInputClass}
                    />
                  </div>
                )}
              </div>
            ))}
          </div>
        )}
      </div>

      <StructuredField
        label="Affinity"
        description="Optional node affinity, pod affinity, and pod anti-affinity rules."
        schemaKind={schemaKind}
        schemaPath={['podSpec', 'scheduling', 'affinity']}
        value={scheduling?.affinity}
        onChange={(next) =>
          updateScheduling({
            affinity: (next && typeof next === 'object' ? next : undefined) as K8sPodScheduling['affinity'],
          })
        }
        example={`nodeAffinity:\n  requiredDuringSchedulingIgnoredDuringExecution:\n    nodeSelectorTerms:\n      - matchExpressions:\n          - key: topology.kubernetes.io/zone\n            operator: In\n            values:\n              - eu-central-1a`}
        minHeight="130px"
        disabled={disabled}
      />
    </div>
  );
}
