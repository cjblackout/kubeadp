import React, { useMemo } from 'react';
import { errorClass, hintClass, invalidClass, monoInputClass } from '../lib/formStyles';
import { describeCronExpression, nextCronRuns, validateCronExpression } from '../utils/cron';
import { formatDateInTimeZone, formatTimeInTimeZone } from '../utils/time';

interface CronPreset {
  label: string;
  cron: string;
}

const PRESETS: CronPreset[] = [
  { label: 'Every 30 min', cron: '*/30 * * * *' },
  { label: 'Every hour', cron: '0 * * * *' },
  { label: 'Every 6 hours', cron: '0 */6 * * *' },
  { label: 'Daily, 9:00', cron: '0 9 * * *' },
  { label: 'Weekdays, 9:00', cron: '0 9 * * 1-5' },
  { label: 'Mondays, 10:00', cron: '0 10 * * 1' },
  { label: 'First of the month, 10:00', cron: '0 10 1 * *' },
];

interface CronScheduleEditorProps {
  id?: string;
  value: string;
  onChange: (value: string) => void;
  /** IANA time zone the schedule runs in; UTC when empty (server default). */
  timeZone?: string;
}

function CronScheduleEditor({ id, value, onChange, timeZone }: CronScheduleEditorProps) {
  const error = useMemo(
    () => (value.trim() ? validateCronExpression(value) : null),
    [value],
  );
  const description = useMemo(
    () => (error ? null : describeCronExpression(value)),
    [value, error],
  );
  const nextRuns = useMemo(() => nextCronRuns(value, timeZone, 5), [value, timeZone]);

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap gap-1.5" role="group" aria-label="Schedule Presets">
        {PRESETS.map((preset) => {
          const active = value.trim() === preset.cron;
          return (
            <button
              key={preset.cron}
              type="button"
              aria-pressed={active}
              onClick={() => onChange(preset.cron)}
              className={`px-3 py-1.5 text-xs font-medium rounded-lg border transition-colors ${
                active
                  ? 'bg-primary-50 text-primary-700 border-primary-200 dark:bg-primary-900/30 dark:text-primary-300 dark:border-primary-800'
                  : 'bg-white text-stone-600 border-stone-200 hover:bg-stone-50'
              }`}
            >
              {preset.label}
            </button>
          );
        })}
      </div>
      <div>
        <input
          id={id}
          type="text"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          required
          placeholder="0 9 * * 1-5"
          className={error ? `${monoInputClass} ${invalidClass}` : monoInputClass}
        />
        {error ? (
          <p className={errorClass}>{error}</p>
        ) : (
          <p className={hintClass}>
            {description ? `${description}. ` : ''}Minute, hour, day of the month, month, day of the week.
          </p>
        )}
      </div>

      {!error && nextRuns.length > 0 && (
        <div>
          <p className={hintClass}>
            Next {nextRuns.length} Runs ({timeZone || 'UTC'})
          </p>
          <ul className="mt-1.5 flex flex-wrap gap-1.5">
            {nextRuns.map((date) => (
              <li
                key={date.getTime()}
                className="rounded-lg border border-stone-100 bg-stone-50 px-2.5 py-1 text-xs tabular-nums text-stone-600"
              >
                {formatDateInTimeZone(date, timeZone)}{' '}
                <span className="font-medium text-stone-800">{formatTimeInTimeZone(date, timeZone)}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

export default CronScheduleEditor;
