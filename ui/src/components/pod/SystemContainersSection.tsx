import React from 'react';
import CollapsibleSection from '../CollapsibleSection';
import EnvVarsSection from './EnvVarsSection';
import { VolumeMountsEditor } from './VolumesSection';
import {
  SYSTEM_CONTAINER_KEYS,
  type InitContainerOverrides,
  type SystemContainerKey,
  type SystemContainerOverrides,
} from './types';
import { podHelpClass } from './styles';

export interface SystemContainersSectionProps {
  value: SystemContainerOverrides | undefined;
  onChange: (next: SystemContainerOverrides | undefined) => void;
  declaredVolumeNames?: string[];
  namespace?: string;
  schemaKind: 'Agent' | 'AgentTemplate';
  disabled?: boolean;
}

function pruneOverride(o: InitContainerOverrides): InitContainerOverrides | undefined {
  const next: InitContainerOverrides = { ...o };
  if (next.extraEnv && next.extraEnv.length === 0) delete next.extraEnv;
  if (next.extraVolumeMounts && next.extraVolumeMounts.length === 0) delete next.extraVolumeMounts;
  return Object.keys(next).length > 0 ? next : undefined;
}

function pruneSystemContainers(sc: SystemContainerOverrides): SystemContainerOverrides | undefined {
  const next: SystemContainerOverrides = { ...sc };
  for (const key of Object.keys(next)) {
    const val = next[key];
    if (val === undefined) {
      delete next[key];
    } else if (val && typeof val === 'object' && Object.keys(val).length === 0) {
      delete next[key];
    }
  }
  return Object.keys(next).length > 0 ? next : undefined;
}

export default function SystemContainersSection({
  value,
  onChange,
  declaredVolumeNames = [],
  namespace,
  schemaKind,
  disabled = false,
}: SystemContainersSectionProps) {
  const updateContainer = (key: SystemContainerKey, patch: Partial<InitContainerOverrides>) => {
    const current = value?.[key] || {};
    const merged = pruneOverride({ ...current, ...patch });
    const next: SystemContainerOverrides = { ...(value || {}) };
    if (merged) {
      next[key] = merged;
    } else {
      delete next[key];
    }
    onChange(pruneSystemContainers(next));
  };

  return (
    <div className="space-y-3">
      <p className={podHelpClass}>
        Override environment variables and volume mounts for individual init and sidecar containers.
      </p>

      {SYSTEM_CONTAINER_KEYS.map(({ key, label, description }) => {
        const current = value?.[key];
        const envCount = current?.extraEnv?.length || 0;
        const mountCount = current?.extraVolumeMounts?.length || 0;
        const parts: string[] = [];
        if (envCount > 0) parts.push(`${envCount} env`);
        if (mountCount > 0) parts.push(`${mountCount} mount${mountCount === 1 ? '' : 's'}`);
        const summary = parts.join(', ');

        return (
          <CollapsibleSection
            key={key}
            title={label}
            description={description}
            defaultOpen={false}
            badge={
              summary ? (
                <span className="inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium bg-stone-100 text-stone-600">
                  {summary}
                </span>
              ) : undefined
            }
          >
            <div className="space-y-5">
              <EnvVarsSection
                value={current?.extraEnv}
                onChange={(extraEnv) => updateContainer(key, { extraEnv })}
                namespace={namespace}
                schemaKind={schemaKind}
                schemaPath={['podSpec', 'systemContainers', key, 'extraEnv', '[]', 'valueFrom']}
                label="Environment Variables"
                description={`Injected only into the ${label} container.`}
                disabled={disabled}
              />
              <div className="border-t border-stone-200 pt-4">
                <VolumeMountsEditor
                  mounts={current?.extraVolumeMounts}
                  onChange={(extraVolumeMounts) => updateContainer(key, { extraVolumeMounts })}
                  declaredVolumeNames={declaredVolumeNames}
                  label="Volume Mounts"
                  description={`Mounted only into the ${label} container.`}
                  disabled={disabled}
                />
              </div>
            </div>
          </CollapsibleSection>
        );
      })}
    </div>
  );
}
