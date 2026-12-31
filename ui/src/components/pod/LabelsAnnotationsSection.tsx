import React from 'react';
import KeyValueRows from './KeyValueRows';

export interface LabelsAnnotationsSectionProps {
  labels: Record<string, string> | undefined;
  annotations: Record<string, string> | undefined;
  onLabelsChange: (next: Record<string, string> | undefined) => void;
  onAnnotationsChange: (next: Record<string, string> | undefined) => void;
  disabled?: boolean;
}

export default function LabelsAnnotationsSection({
  labels,
  annotations,
  onLabelsChange,
  onAnnotationsChange,
  disabled = false,
}: LabelsAnnotationsSectionProps) {
  return (
    <div className="space-y-6">
      <KeyValueRows
        label="Pod Labels"
        description="Applied to the pod template for Network Policy selectors, monitoring, or discovery."
        value={labels}
        onChange={onLabelsChange}
        keyPlaceholder="network-policy"
        valuePlaceholder="agent-restricted"
        addLabel="Add Label"
        disabled={disabled}
      />

      <div className="border-t border-stone-200 pt-5">
        <KeyValueRows
          label="Pod Annotations"
          description="Applied to the pod template. Changing annotations triggers a rolling update."
          value={annotations}
          onChange={onAnnotationsChange}
          keyPlaceholder="checksum/config"
          valuePlaceholder="sha256-digest"
          addLabel="Add Annotation"
          disabled={disabled}
        />
      </div>
    </div>
  );
}
