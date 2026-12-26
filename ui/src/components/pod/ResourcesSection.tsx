import React from 'react';
import QuantityInput from './QuantityInput';
import StructuredField from './StructuredField';
import type { K8sResourceRequirements } from './types';
import { podHelpClass } from './styles';

export interface ResourcesSectionProps {
  value: K8sResourceRequirements | undefined;
  onChange: (next: K8sResourceRequirements | undefined) => void;
  schemaKind: 'Agent' | 'AgentTemplate';
  disabled?: boolean;
}

function stripStandard(map: Record<string, string> | undefined): Record<string, string> | undefined {
  if (!map) return undefined;
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(map)) {
    if (k !== 'cpu' && k !== 'memory') out[k] = v;
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

function pruneResources(res: K8sResourceRequirements): K8sResourceRequirements | undefined {
  const next: K8sResourceRequirements = { ...res };
  if (next.requests && Object.keys(next.requests).length === 0) delete next.requests;
  if (next.limits && Object.keys(next.limits).length === 0) delete next.limits;
  return Object.keys(next).length > 0 ? next : undefined;
}

export default function ResourcesSection({
  value,
  onChange,
  schemaKind,
  disabled = false,
}: ResourcesSectionProps) {
  const updateKey = (bucket: 'requests' | 'limits', key: 'cpu' | 'memory', raw: string) => {
    const base: K8sResourceRequirements = { ...(value || {}) };
    const map: Record<string, string> = { ...(base[bucket] || {}) };
    if (raw.trim()) {
      map[key] = raw.trim();
    } else {
      delete map[key];
    }
    if (Object.keys(map).length > 0) {
      base[bucket] = map;
    } else {
      delete base[bucket];
    }
    onChange(pruneResources(base));
  };

  const extendedResources = (() => {
    const req = stripStandard(value?.requests);
    const lim = stripStandard(value?.limits);
    const claims = value?.claims;
    const out: Record<string, unknown> = {};
    if (req) out.requests = req;
    if (lim) out.limits = lim;
    if (claims !== undefined) out.claims = claims;
    return Object.keys(out).length > 0 ? out : undefined;
  })();

  const handleExtendedChange = (nextExt: unknown) => {
    const base: K8sResourceRequirements = { ...(value || {}) };
    const ext = (nextExt && typeof nextExt === 'object' ? nextExt : {}) as Record<string, unknown>;

    const reqCpu = base.requests?.cpu;
    const reqMem = base.requests?.memory;
    const nextReq: Record<string, string> = {
      ...((ext.requests && typeof ext.requests === 'object' ? ext.requests : {}) as Record<string, string>),
    };
    if (reqCpu) nextReq.cpu = reqCpu;
    if (reqMem) nextReq.memory = reqMem;
    if (Object.keys(nextReq).length > 0) base.requests = nextReq;
    else delete base.requests;

    const limCpu = base.limits?.cpu;
    const limMem = base.limits?.memory;
    const nextLim: Record<string, string> = {
      ...((ext.limits && typeof ext.limits === 'object' ? ext.limits : {}) as Record<string, string>),
    };
    if (limCpu) nextLim.cpu = limCpu;
    if (limMem) nextLim.memory = limMem;
    if (Object.keys(nextLim).length > 0) base.limits = nextLim;
    else delete base.limits;

    if ('claims' in ext && ext.claims !== undefined) {
      base.claims = ext.claims;
    } else {
      delete base.claims;
    }

    onChange(pruneResources(base));
  };

  return (
    <div className="space-y-4">
      <p className={podHelpClass}>
        Compute requests and limits for the agent container. Leave empty to use cluster defaults.
      </p>
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <QuantityInput
          id="pod-req-cpu"
          label="CPU Request"
          kind="cpu"
          value={value?.requests?.cpu || ''}
          onChange={(v) => updateKey('requests', 'cpu', v)}
          placeholder="500"
          disabled={disabled}
        />
        <QuantityInput
          id="pod-lim-cpu"
          label="CPU Limit"
          kind="cpu"
          value={value?.limits?.cpu || ''}
          onChange={(v) => updateKey('limits', 'cpu', v)}
          placeholder="2000"
          disabled={disabled}
        />
        <QuantityInput
          id="pod-req-mem"
          label="Memory Request"
          kind="memory"
          value={value?.requests?.memory || ''}
          onChange={(v) => updateKey('requests', 'memory', v)}
          placeholder="512"
          disabled={disabled}
        />
        <QuantityInput
          id="pod-lim-mem"
          label="Memory Limit"
          kind="memory"
          value={value?.limits?.memory || ''}
          onChange={(v) => updateKey('limits', 'memory', v)}
          placeholder="2048"
          disabled={disabled}
        />
      </div>

      <StructuredField
        label="Extended Resources and Claims"
        description="Optional YAML for additional resources such as GPUs or resource claims."
        schemaKind={schemaKind}
        schemaPath={['podSpec', 'resources']}
        value={extendedResources}
        onChange={handleExtendedChange}
        example={`requests:\n  nvidia.com/gpu: "1"\nlimits:\n  nvidia.com/gpu: "1"`}
        minHeight="84px"
        disabled={disabled}
      />
    </div>
  );
}
