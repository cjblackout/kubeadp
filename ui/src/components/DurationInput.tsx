import { useState } from 'react';
import { inputClass, invalidClass } from '../lib/formStyles';
import Select from './Select';

/** What the value holds: a Go duration such as "30m", or a whole number of seconds or minutes. */
export type DurationBase = 'duration' | 'seconds' | 'minutes';
type Unit = 's' | 'm' | 'h';

const SECONDS: Record<Unit, number> = { s: 1, m: 60, h: 3600 };
const UNIT_LABELS: Record<Unit, string> = { s: 'seconds', m: 'minutes', h: 'hours' };

/** The seconds of a stored value; undefined when it is empty or finer than a second. */
export function durationSeconds(value: string, base: DurationBase = 'duration'): number | undefined {
  const v = value.trim();
  if (!v) return undefined;
  if (base !== 'duration') return /^\d+$/.test(v) ? Number(v) * (base === 'minutes' ? 60 : 1) : undefined;
  if (!/^(\d+[smh])+$/.test(v)) return undefined;
  return [...v.matchAll(/(\d+)([smh])/g)].reduce((sum, [, n, u]) => sum + Number(n) * SECONDS[u as Unit], 0);
}

function largestUnit(seconds: number): Unit {
  if (seconds > 0 && seconds % 3600 === 0) return 'h';
  return seconds > 0 && seconds % 60 === 0 ? 'm' : 's';
}

interface DurationInputProps {
  id: string;
  /** Names the unit list for screen readers. */
  label: string;
  value: string;
  onChange: (value: string) => void;
  base?: DurationBase;
  /** The value that applies when the field is empty, in the same form as `value`. */
  defaultValue?: string;
  /** Unit of an empty field without a default. */
  defaultUnit?: Unit;
  invalid?: boolean;
}

/** A length of time: a number and its unit. The stored value changes only when the user edits it. */
export default function DurationInput({
  id,
  label,
  value,
  onChange,
  base = 'duration',
  defaultValue = '',
  defaultUnit = 'm',
  invalid = false,
}: DurationInputProps) {
  const seconds = durationSeconds(value, base);
  const fallback = durationSeconds(defaultValue, base);
  const [chosen, setChosen] = useState<Unit | undefined>();
  const fits = (u: Unit) => seconds === undefined || seconds % SECONDS[u] === 0;
  const unit =
    chosen && fits(chosen)
      ? chosen
      : seconds !== undefined
        ? largestUnit(seconds)
        : fallback !== undefined
          ? largestUnit(fallback)
          : defaultUnit;
  const boxClass = invalid ? `${inputClass} ${invalidClass}` : inputClass;

  // A stored value this control cannot show as a number and a unit stays text.
  if (value.trim() && seconds === undefined) {
    return <input id={id} type="text" value={value} onChange={(e) => onChange(e.target.value)} className={boxClass} />;
  }

  const emit = (amount: number, u: Unit) => {
    const total = amount * SECONDS[u];
    if (base === 'duration') onChange(`${amount}${u}`);
    else onChange(String(base === 'minutes' ? total / 60 : total));
  };

  return (
    <div className="flex gap-2">
      <input
        id={id}
        type="number"
        min={0}
        step={1}
        inputMode="numeric"
        value={seconds === undefined ? '' : seconds / SECONDS[unit]}
        onChange={(e) => {
          const amount = parseInt(e.target.value, 10);
          setChosen(unit);
          if (Number.isNaN(amount)) onChange('');
          else emit(Math.abs(amount), unit);
        }}
        placeholder={fallback === undefined ? undefined : String(fallback / SECONDS[unit])}
        className={boxClass}
      />
      <Select
        value={unit}
        onChange={(next) => {
          const u = next as Unit;
          setChosen(u);
          if (seconds !== undefined) emit(seconds / SECONDS[unit], u);
        }}
        options={(base === 'minutes' ? (['m', 'h'] as Unit[]) : (['s', 'm', 'h'] as Unit[])).map((u) => ({
          value: u,
          label: UNIT_LABELS[u],
        }))}
        aria-label={`${label} Unit`}
        className="w-32 shrink-0"
      />
    </div>
  );
}
