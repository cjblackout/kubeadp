import React, { useState } from 'react';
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
}: PodSpecEditorProps) {
  const spec = value || {};

  const advancedSummaryParts = [
    summarizeSecurity(value),
    summarizeLifecycle(value),
    summarizeLabelsAnnotations(value),
    summarizeSystemContainers(value),
  ].filter(Boolean);

  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [advancedShown, setAdvancedShown] = useState(false);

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

  return (
    <InvalidYamlContext.Provider value={onInvalidYamlChange}>
    <div className="space-y-3" data-testid="pod-spec-editor">
      <CollapsibleSection
        id="pod-section-resources"
        title="Resources"
        description="CPU, memory, and extended resource requests and limits."
        defaultOpen={false}
        badge={<SummaryBadge text={summarizeResources(value)} />}
      >
        <ResourcesSection
          value={spec.resources}
          onChange={(resources) => patch({ resources })}
          schemaKind={schemaKind}
          disabled={disabled}
        />
      </CollapsibleSection>

      <CollapsibleSection
        id="pod-section-env"
        title="Environment Variables"
        description="Values, Secret keys, Config Map keys, and pod field references injected into all containers."
        defaultOpen={false}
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
        title="Volumes and Mounts"
        description="Additional volumes and container mount paths for the agent pod."
        defaultOpen={false}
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
        title="Scheduling"
        description="Runtime class, node selector, tolerations, and affinity rules."
        defaultOpen={false}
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

      <div className="pt-1">
        <button
          type="button"
          aria-expanded={advancedOpen}
          onClick={() => {
            setAdvancedShown(true);
            setAdvancedOpen((o) => !o);
          }}
          className="flex items-center gap-2 text-xs font-display font-medium text-stone-600 hover:text-stone-900 transition-colors py-1"
        >
          <svg
            className={`w-3.5 h-3.5 transition-transform ${advancedOpen ? 'rotate-90' : ''}`}
            viewBox="0 0 20 20"
            fill="currentColor"
            aria-hidden="true"
          >
            <path
              fillRule="evenodd"
              d="M7.21 14.77a.75.75 0 01.02-1.06L11.168 10 7.23 6.29a.75.75 0 111.04-1.08l4.5 4.25a.75.75 0 010 1.08l-4.5 4.25a.75.75 0 01-1.06-.02z"
              clipRule="evenodd"
            />
          </svg>
          <span>Advanced Pod Settings</span>
          {advancedSummaryParts.length > 0 && (
            <SummaryBadge text={advancedSummaryParts.join(' · ')} />
          )}
        </button>

        {advancedShown && (
          <div hidden={!advancedOpen} className="mt-3 space-y-3 pl-2 border-l-2 border-stone-200">
            <CollapsibleSection
              id="pod-section-security"
              title="Security"
              description="Pod and container security contexts, capabilities, and seccomp profiles."
              defaultOpen={false}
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
              title="Lifecycle"
              description="Post start and pre stop container lifecycle hooks."
              defaultOpen={false}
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
              title="Labels and Annotations"
              description="Additional metadata labels and annotations placed on the pod template."
              defaultOpen={false}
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
              title="System Containers"
              description="Per-container environment and volume mount overrides for init and sidecar containers."
              defaultOpen={false}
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
          </div>
        )}
      </div>
    </div>
    </InvalidYamlContext.Provider>
  );
}
