import React from 'react';
import { InvalidYamlContext, type InvalidYaml } from './invalidYaml';
import CollapsibleSection from '../CollapsibleSection';
import ResourcesSection from './ResourcesSection';
import EnvVarsSection from './EnvVarsSection';
import VolumesSection from './VolumesSection';
import SchedulingSection from './SchedulingSection';
import SecuritySection from './SecuritySection';
import LifecycleSection from './LifecycleSection';
import LabelsAnnotationsSection from './LabelsAnnotationsSection';
import SystemContainersSection from './SystemContainersSection';
import {
  isPodSpecEmpty,
  summarizeEnvVars,
  summarizeLabelsAnnotations,
  summarizeLifecycle,
  summarizeResources,
  summarizeScheduling,
  summarizeSecurity,
  summarizeSystemContainers,
  summarizeVolumes,
  type AgentPodSpec,
} from './types';

export interface PodSpecEditorProps {
  /** Current podSpec value (may be undefined when unset). */
  value: AgentPodSpec | undefined;
  /** Called with updated podSpec, or undefined when all fields are cleared. */
  onChange: (next: AgentPodSpec | undefined) => void;
  /** Namespace used for cluster reference pickers (Secrets, Config Maps, PVCs). */
  namespace?: string;
  /** CRD kind used for Structured Field schema validation. */
  schemaKind: 'Agent' | 'AgentTemplate';
  /** Collects the YAML fields that are invalid; the form refuses to save while there is any. */
  onInvalidYamlChange?: React.Dispatch<React.SetStateAction<InvalidYaml>>;
  disabled?: boolean;
  /** Only the compute resources, everything but them, or all of it. */
  part?: 'all' | 'resources' | 'rest';
}

function SummaryBadge({ text }: { text: string }) {
  if (!text) return null;
  return (
    <span className="inline-flex items-center px-2 py-0.5 rounded-full text-[11px] font-medium bg-stone-100 text-stone-600 truncate max-w-[260px]">
      {text}
    </span>
  );
}

/**
 * Shared pod configuration editor used by both Agent and Agent Template forms.
 * Sections start collapsed when unset and display a one-line summary when set.
 * Rarely used sections sit inside a collapsed Advanced disclosure.
 * Unknown fields on `value` are preserved unchanged on every edit.
 */
export default function PodSpecEditor({
  value,
  onChange,
  namespace,
  schemaKind,
  onInvalidYamlChange,
  disabled = false,
  part = 'all',
}: PodSpecEditorProps) {
  const spec = value || {};

  const advancedSummaryParts = [
    summarizeSecurity(value),
    summarizeLifecycle(value),
    summarizeLabelsAnnotations(value),
    summarizeSystemContainers(value),
  ].filter(Boolean);

  const patch = (partial: Partial<AgentPodSpec>) => {
    const next: AgentPodSpec = { ...spec, ...partial };
    for (const key of Object.keys(partial)) {
      if (next[key] === undefined) {
        delete next[key];
      }
    }
    onChange(isPodSpecEmpty(next) ? undefined : next);
  };

  const declaredVolumeNames = (spec.extraVolumes || []).map((v) => v.name).filter(Boolean);

  const resources = (
    <ResourcesSection
      value={spec.resources}
      onChange={(resources) => patch({ resources })}
      schemaKind={schemaKind}
      disabled={disabled}
    />
  );
  const common = (
    <>
      <CollapsibleSection
        id="pod-section-env"
        level="subsection"
        title="Environment Variables"
        badge={<SummaryBadge text={summarizeEnvVars(spec.extraEnv)} />}
      >
        <EnvVarsSection
          value={spec.extraEnv}
          onChange={(extraEnv) => patch({ extraEnv })}
          namespace={namespace}
          schemaKind={schemaKind}
          disabled={disabled}
        />
      </CollapsibleSection>

      <CollapsibleSection
        id="pod-section-volumes"
        level="subsection"
        title="Volumes and Mounts"
        badge={<SummaryBadge text={summarizeVolumes(value)} />}
      >
        <VolumesSection
          volumes={spec.extraVolumes}
          mounts={spec.extraVolumeMounts}
          onVolumesChange={(extraVolumes) => patch({ extraVolumes })}
          onMountsChange={(extraVolumeMounts) => patch({ extraVolumeMounts })}
          namespace={namespace}
          schemaKind={schemaKind}
          disabled={disabled}
        />
      </CollapsibleSection>

      <CollapsibleSection
        id="pod-section-scheduling"
        level="subsection"
        title="Scheduling"
        badge={<SummaryBadge text={summarizeScheduling(value)} />}
      >
        <SchedulingSection
          scheduling={spec.scheduling}
          runtimeClassName={spec.runtimeClassName}
          onSchedulingChange={(scheduling) => patch({ scheduling })}
          onRuntimeClassChange={(runtimeClassName) => patch({ runtimeClassName })}
          namespace={namespace}
          schemaKind={schemaKind}
          disabled={disabled}
        />
      </CollapsibleSection>
    </>
  );
  const rare = (
    <>
      <CollapsibleSection
        id="pod-section-security"
        level="subsection"
        title="Security"
        badge={<SummaryBadge text={summarizeSecurity(value)} />}
      >
        <SecuritySection
          podSecurityContext={spec.podSecurityContext}
          securityContext={spec.securityContext}
          onPodSecurityContextChange={(podSecurityContext) => patch({ podSecurityContext })}
          onSecurityContextChange={(securityContext) => patch({ securityContext })}
          schemaKind={schemaKind}
          disabled={disabled}
        />
      </CollapsibleSection>

      <CollapsibleSection
        id="pod-section-lifecycle"
        level="subsection"
        title="Lifecycle"
        badge={<SummaryBadge text={summarizeLifecycle(value)} />}
      >
        <LifecycleSection
          value={spec.lifecycle}
          onChange={(lifecycle) => patch({ lifecycle })}
          schemaKind={schemaKind}
          disabled={disabled}
        />
      </CollapsibleSection>

      <CollapsibleSection
        id="pod-section-labels"
        level="subsection"
        title="Labels and Annotations"
        badge={<SummaryBadge text={summarizeLabelsAnnotations(value)} />}
      >
        <LabelsAnnotationsSection
          labels={spec.labels}
          annotations={spec.annotations}
          onLabelsChange={(labels) => patch({ labels })}
          onAnnotationsChange={(annotations) => patch({ annotations })}
          disabled={disabled}
        />
      </CollapsibleSection>

      <CollapsibleSection
        id="pod-section-system-containers"
        level="subsection"
        title="System Containers"
        badge={<SummaryBadge text={summarizeSystemContainers(value)} />}
      >
        <SystemContainersSection
          value={spec.systemContainers}
          onChange={(systemContainers) => patch({ systemContainers })}
          declaredVolumeNames={declaredVolumeNames}
          namespace={namespace}
          schemaKind={schemaKind}
          disabled={disabled}
        />
      </CollapsibleSection>
    </>
  );

  return (
    <InvalidYamlContext.Provider value={onInvalidYamlChange}>
      <div className="space-y-3" data-testid="pod-spec-editor">
        {part === 'resources' && resources}
        {part === 'rest' && (
          <>
            {common}
            {rare}
          </>
        )}
        {part === 'all' && (
          <>
            <CollapsibleSection
              id="pod-section-resources"
              level="subsection"
              title="Resources"
              badge={<SummaryBadge text={summarizeResources(value)} />}
            >
              {resources}
            </CollapsibleSection>
            {common}
            <CollapsibleSection
              id="pod-section-advanced"
              level="subsection"
              title="Advanced Pod Settings"
              badge={
                advancedSummaryParts.length > 0 ? (
                  <SummaryBadge text={advancedSummaryParts.join(' · ')} />
                ) : undefined
              }
            >
              <div className="space-y-3">{rare}</div>
            </CollapsibleSection>
          </>
        )}
      </div>
    </InvalidYamlContext.Provider>
  );
}
