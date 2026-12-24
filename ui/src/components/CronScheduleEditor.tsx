import React, { useMemo } from 'react';
import { describeCronExpression, nextCronRuns, validateCronExpression } from '../utils/cron';

interface CronPreset {
  label: string;
  cron: string;
}

const PRESETS: CronPreset[] = [
  { label: 'Every hour', cron: '0 * * * *' },
  { label: 'Daily at 9am', cron: '0 9 * * *' },
  { label: 'Weekdays at 9am', cron: '0 9 * * 1-5' },
  { label: 'Daily at midnight', cron: '0 0 * * *' },
  { label: 'Weekly (Monday)', cron: '0 10 * * 1' },
  { label: 'Monthly (1st)', cron: '0 10 1 * *' },
  { label: 'Every 30 min', cron: '*/30 * * * *' },
  { label: 'Every 6 hours', cron: '0 */6 * * *' },
];

const CRON_FIELDS = ['Minute', 'Hour', 'Day (Month)', 'Month', 'Day (Week)'];

interface CronScheduleEditorProps {
  value: string;
  onChange: (value: string) => void;
  /** IANA time zone the schedule runs in; UTC when empty (server default). */
  timeZone?: string;
}

function CronScheduleEditor({ value, onChange, timeZone }: CronScheduleEditorProps) {
  const error = useMemo(
    () => (value.trim() ? validateCronExpression(value) : null),
    [value],
  );
  const description = useMemo(
    () => (error ? null : describeCronExpression(value)),
    [value, error],
  );
  const nextRuns = useMemo(() => nextCronRuns(value, timeZone, 5), [value, timeZone]);
  const parts = value.trim().split(/\s+/).filter(Boolean);
  const hasFiveFields = parts.length === 5;

  return (
    <div className="space-y-3">
      {/* Input */}
      <div>
        <input
          type="text"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          required
          placeholder="0 9 * * 1-5"
          className="block w-full px-3 py-2 rounded-lg border border-stone-200 shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 font-mono placeholder:text-stone-300 placeholder:font-body"
        />
        {error ? (
          <p className="mt-1.5 text-xs text-red-500">{error}</p>
        ) : (
          description && (
            <p className="mt-1.5 text-xs text-primary-600 font-medium">{description}</p>
          )
        )}
      </div>

      {/* Field labels */}
      {hasFiveFields && (
        <div className="flex gap-1">
          {parts.map((part, idx) => (
            <div key={idx} className="flex-1 text-center">
              <div className="bg-stone-100 rounded px-2 py-1 text-xs font-mono text-stone-700">{part}</div>
              <div className="text-[9px] text-stone-400 mt-0.5 uppercase tracking-wider">{CRON_FIELDS[idx]}</div>
            </div>
          ))}
        </div>
      )}

      {/* Presets */}
      <div>
        <p className="text-[10px] font-display font-medium text-stone-400 uppercase tracking-wider mb-1.5">Quick Presets</p>
        <div className="flex flex-wrap gap-1.5">
          {PRESETS.map((preset) => (
            <button
              key={preset.cron}
              type="button"
              onClick={() => onChange(preset.cron)}
              className={`px-2.5 py-1 text-[11px] font-medium rounded-md border transition-colors ${
                value.trim() === preset.cron
                  ? 'bg-primary-50 text-primary-700 border-primary-200'
                  : 'bg-white text-stone-500 border-stone-200 hover:bg-stone-50 hover:text-stone-700'
              }`}
            >
              {preset.label}
            </button>
          ))}
        </div>
      </div>

      {/* Next runs preview */}
      {!error && nextRuns.length > 0 && (
        <div className="bg-stone-50 rounded-lg border border-stone-100 p-3">
          <p className="text-[10px] font-display font-medium text-stone-400 uppercase tracking-wider mb-2">
            Next {nextRuns.length} Executions ({timeZone || 'UTC'})
          </p>
          <div className="space-y-1">
            {nextRuns.map((date, idx) => (
              <div key={idx} className="flex items-center justify-between gap-3 text-xs">
                <span className="text-stone-500 font-mono text-[11px]">
                  {date.toLocaleDateString('en-GB', {
                    timeZone: timeZone || 'UTC',
                    weekday: 'short',
                    month: 'short',
                    day: 'numeric',
                  })}
                </span>
                <span className="text-stone-700 font-mono text-[11px]">
                  {date.toLocaleTimeString('en-GB', {
                    timeZone: timeZone || 'UTC',
                    hour: '2-digit',
                    minute: '2-digit',
                    hour12: false,
                  })}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}

export default CronScheduleEditor;
