import Checkbox from './Checkbox';

const ENGINE_TERMS: Partial<Record<string, { url: string; engineName: string }>> = {
  antigravity: { url: 'https://antigravity.google/terms', engineName: 'Antigravity' },
};

export function engineHasTermsScreen(engine: string | undefined): boolean {
  return Boolean(engine && ENGINE_TERMS[engine]);
}

/** The terms of the engine, for engines that have terms of their own to accept. */
export function EngineTermsLink({ engine }: { engine: string | undefined }) {
  const info = engine ? ENGINE_TERMS[engine] : undefined;
  if (!info) return null;
  return (
    <a
      href={info.url}
      target="_blank"
      rel="noopener noreferrer"
      className="text-xs text-primary-600 dark:text-primary-400 underline"
    >
      {info.engineName} Terms of Service
    </a>
  );
}

interface DataSharingFieldProps {
  id: string;
  engine: string | undefined;
  checked: boolean;
  /** The value comes from the template; a change sets it on the agent. */
  inherited?: boolean;
  onChange: (checked: boolean) => void;
}

/** The data-sharing choice, for engines that have one. */
export default function DataSharingField({
  id,
  engine,
  checked,
  inherited = false,
  onChange,
}: DataSharingFieldProps) {
  const info = engine ? ENGINE_TERMS[engine] : undefined;
  if (!info) return null;
  return (
    <Checkbox
      id={id}
      checked={checked}
      onChange={onChange}
      label="Data Sharing"
      hint={
        inherited ? 'Inherited from template.' : `Share usage data with the provider of ${info.engineName}.`
      }
    />
  );
}
