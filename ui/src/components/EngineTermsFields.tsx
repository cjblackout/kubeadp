import React from 'react';

export interface EngineTermsValue {
  accepted: boolean;
  dataSharing: boolean;
}

const ENGINE_TERMS_LINKS: Partial<Record<string, { label: string; url: string; engineName: string }>> = {
  antigravity: {
    label: 'Antigravity Terms of Service',
    url: 'https://antigravity.google/terms',
    engineName: 'Antigravity',
  },
};

export function getEngineTermsInfo(engine: string | undefined) {
  if (!engine) return undefined;
  return ENGINE_TERMS_LINKS[engine];
}

export function engineHasTermsScreen(engine: string | undefined): boolean {
  return Boolean(getEngineTermsInfo(engine));
}

interface SwitchRowProps {
  id: string;
  label: string;
  description: React.ReactNode;
  checked: boolean;
  onChange: (checked: boolean) => void;
}

function SwitchRow({ id, label, description, checked, onChange }: SwitchRowProps) {
  return (
    <div className="flex items-start justify-between gap-4 py-2">
      <div className="space-y-0.5">
        <label htmlFor={id} className="text-sm font-medium text-stone-800 cursor-pointer">
          {label}
        </label>
        <p className="text-xs text-stone-500">{description}</p>
      </div>
      <button
        id={id}
        type="button"
        role="switch"
        aria-checked={checked}
        onClick={() => onChange(!checked)}
        className={`relative inline-flex h-6 w-11 shrink-0 cursor-pointer rounded-full border-2 border-transparent transition-colors focus:outline-none focus:ring-2 focus:ring-teal-500 focus:ring-offset-2 ${
          checked ? 'bg-teal-600' : 'bg-stone-300'
        }`}
      >
        <span
          className={`pointer-events-none inline-block h-5 w-5 transform rounded-full bg-white shadow transition-transform ${
            checked ? 'translate-x-5' : 'translate-x-0'
          }`}
        />
      </button>
    </div>
  );
}

interface EngineTermsFieldsProps {
  engine: string | undefined;
  value: EngineTermsValue;
  /** The values shown come from the template; a change sets them on the agent. */
  inherited?: boolean;
  onChange: (next: EngineTermsValue) => void;
  idPrefix?: string;
}

export default function EngineTermsFields({
  engine,
  value,
  inherited = false,
  onChange,
  idPrefix = 'engine-terms',
}: EngineTermsFieldsProps) {
  const info = getEngineTermsInfo(engine);
  if (!info) return null;

  return (
    <div
      data-testid={`${idPrefix}-section`}
      className="rounded-lg border border-stone-200 bg-stone-50/70 px-4 py-3 space-y-1 divide-y divide-stone-200"
    >
      <div className="pb-2">
        <div className="flex items-center justify-between gap-4">
          <p className="text-sm font-semibold text-stone-800">Engine Terms</p>
          {inherited && <span className="text-xs text-stone-500">Inherited From Template</span>}
        </div>
        <p className="text-xs text-stone-500">
          Review the{' '}
          <a
            href={info.url}
            target="_blank"
            rel="noopener noreferrer"
            className="text-teal-700 dark:text-teal-400 underline hover:text-teal-800 dark:hover:text-teal-300"
          >
            {info.label}
          </a>
          . kubeadp never accepts terms itself.
        </p>
      </div>
      <SwitchRow
        id={`${idPrefix}-accepted`}
        label="Terms Accepted"
        description={`Declare that the administrator has accepted the terms for ${info.engineName}.`}
        checked={value.accepted}
        onChange={(accepted) => onChange({ ...value, accepted })}
      />
      <SwitchRow
        id={`${idPrefix}-data-sharing`}
        label="Data Sharing"
        description={`Allow usage data sharing with ${info.engineName} where a supported setting exists. Defaults to off.`}
        checked={value.dataSharing}
        onChange={(dataSharing) => onChange({ ...value, dataSharing })}
      />
    </div>
  );
}
