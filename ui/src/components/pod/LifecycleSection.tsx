import React from 'react';
import StructuredField from './StructuredField';
import type { K8sLifecycle } from './types';
import { podHelpClass } from './styles';

export interface LifecycleSectionProps {
  value: K8sLifecycle | undefined;
  onChange: (next: K8sLifecycle | undefined) => void;
  schemaKind: 'Agent' | 'AgentTemplate';
  disabled?: boolean;
}

function pruneLifecycle(lc: K8sLifecycle): K8sLifecycle | undefined {
  const next: K8sLifecycle = { ...lc };
  if (next.postStart && Object.keys(next.postStart).length === 0) delete next.postStart;
  if (next.preStop && Object.keys(next.preStop).length === 0) delete next.preStop;
  return Object.keys(next).length > 0 ? next : undefined;
}

export default function LifecycleSection({
  value,
  onChange,
  schemaKind,
  disabled = false,
}: LifecycleSectionProps) {
  const update = (patch: Partial<K8sLifecycle>) => {
    onChange(pruneLifecycle({ ...(value || {}), ...patch }));
  };

  return (
    <div className="space-y-5">
      <p className={podHelpClass}>
        Configure container lifecycle hooks that run on start and before termination.
      </p>

      <StructuredField
        label="Post Start Hook"
        description="Runs in parallel with the container entrypoint. Failures restart the container."
        schemaKind={schemaKind}
        schemaPath={['podSpec', 'lifecycle', 'postStart']}
        value={value?.postStart}
        onChange={(next) =>
          update({ postStart: next && typeof next === 'object' ? (next as Record<string, unknown>) : undefined })
        }
        example={`exec:\n  command:\n    - /bin/sh\n    - -c\n    - echo started`}
        minHeight="110px"
        disabled={disabled}
      />

      <StructuredField
        label="Pre Stop Hook"
        description="Runs before the container receives the termination signal."
        schemaKind={schemaKind}
        schemaPath={['podSpec', 'lifecycle', 'preStop']}
        value={value?.preStop}
        onChange={(next) =>
          update({ preStop: next && typeof next === 'object' ? (next as Record<string, unknown>) : undefined })
        }
        example={`sleep:\n  seconds: 5`}
        minHeight="110px"
        disabled={disabled}
      />
    </div>
  );
}
