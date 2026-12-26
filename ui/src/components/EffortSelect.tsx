import Select from './Select';

const LEVELS = ['low', 'medium', 'high', 'max'];
const LABELS: Record<string, string> = { low: 'Low', medium: 'Medium', high: 'High', max: 'Maximum' };

/** The reasoning effort. A stored level that is not in the list stays selectable. */
export default function EffortSelect({ id, value, onChange }: { id: string; value: string; onChange: (value: string) => void }) {
  const levels = value && !LEVELS.includes(value) ? [...LEVELS, value] : LEVELS;
  return (
    <Select
      id={id}
      value={value}
      onChange={onChange}
      placeholder="Default"
      options={[{ value: '', label: 'Default' }, ...levels.map((l) => ({ value: l, label: LABELS[l] ?? l }))]}
    />
  );
}
