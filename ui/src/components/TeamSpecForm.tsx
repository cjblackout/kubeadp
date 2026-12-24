import React from 'react';
import { TeamSpec } from '../api/client';
import CollapsibleSection from './CollapsibleSection';
import Checkbox from './Checkbox';
import { inputClass, labelClass } from './ProjectSpecForm';

export function validateTeamSpec(_spec: TeamSpec): string[] {
  return [];
}

export function cleanTeamSpec(spec: TeamSpec): TeamSpec {
  const out: TeamSpec = {};
  if (spec.displayName?.trim()) out.displayName = spec.displayName.trim();
  if (spec.description?.trim()) out.description = spec.description.trim();

  if (spec.a2a) {
    const a2a: NonNullable<TeamSpec['a2a']> = {};
    if (spec.a2a.enabled !== undefined) a2a.enabled = spec.a2a.enabled;
    if (Object.keys(a2a).length > 0) out.a2a = a2a;
  }

  return out;
}

interface TeamSpecFormProps {
  value: TeamSpec;
  onChange: (next: TeamSpec) => void;
  showDisplayName?: boolean;
}

export const TeamSpecForm: React.FC<TeamSpecFormProps> = ({
  value,
  onChange,
  showDisplayName = true,
}) => {
  const a2a = value.a2a || {};

  return (
    <div className="space-y-6">
      {showDisplayName && (
        <div>
          <label htmlFor="team-displayName" className={labelClass}>
            Display Name
          </label>
          <input
            type="text"
            id="team-displayName"
            value={value.displayName || ''}
            onChange={(e) => onChange({ ...value, displayName: e.target.value })}
            placeholder="My Team"
            className={inputClass}
          />
        </div>
      )}

      <div>
        <label htmlFor="team-description" className={labelClass}>
          Description
        </label>
        <textarea
          id="team-description"
          value={value.description || ''}
          onChange={(e) => onChange({ ...value, description: e.target.value })}
          rows={3}
          placeholder="What does this team work on?"
          className={inputClass}
        />
      </div>

      {/* A2A */}
      <CollapsibleSection
        title="A2A Communication"
        defaultOpen={a2a.enabled === false}
      >
        <div className="space-y-4">
          <Checkbox
            id="team-a2a-enabled"
            checked={a2a.enabled !== false}
            onChange={(checked) => onChange({ ...value, a2a: { ...a2a, enabled: checked } })}
            label="Enable A2A communication within this team"
            hint="When disabled, members of this team cannot message, reply to or see each other in the directory; an allow rule cannot override this."
          />
        </div>
      </CollapsibleSection>
    </div>
  );
};

export default TeamSpecForm;
