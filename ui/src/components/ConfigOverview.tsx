import React from 'react';

type Spec = Record<string, unknown>;

/** The sections of the settings form, with the spec fields each one holds. */
const SECTIONS: Array<{ title: string; keys: string[] }> = [
  { title: 'System', keys: ['systemImage', 'clusterDomain', 'cleanup'] },
  { title: 'Proxy', keys: ['proxy'] },
  { title: 'Observability', keys: ['observability'] },
  { title: 'Agent Defaults', keys: ['agentDefaults'] },
  { title: 'Job Execution', keys: ['workerDefaults'] },
  { title: 'Job Defaults', keys: ['jobDefaults'] },
  { title: 'Messaging Audit', keys: ['a2a'] },
];

/** Words of a field name that are not simply its words with capitals. */
const WORDS: Record<string, string> = {
  a2a: 'A2A',
  api: 'API',
  ca: 'CA',
  gc: 'GC',
  http: 'HTTP',
  https: 'HTTPS',
  id: 'ID',
  llm: 'LLM',
  mcp: 'MCP',
  ttl: 'TTL',
  url: 'URL',
};

/** Parents that only hold the settings of their section. */
const SILENT = new Set(['systemImage', 'proxy', 'openTelemetry', 'observability', 'agentDefaults', 'workerDefaults', 'jobDefaults', 'cleanup']);

/** Labels of the settings form where the field name says something else. */
const LABELS: Record<string, string> = {
  'cleanup.ttlSecondsAfterFinished': 'Finished Job Retention',
  'cleanup.maxRetainedJobs': 'Retained Finished Jobs',
};

/** Seconds in the largest unit that divides them. */
function seconds(value: string): string {
  const n = Number(value);
  const [unit, size] = ([['days', 86400], ['hours', 3600], ['minutes', 60]] as const).find(([, s]) => n >= s && n % s === 0) ?? ['seconds', 1];
  const count = n / size;
  return `${count} ${count === 1 ? unit.slice(0, -1) : unit}`;
}

export function settingLabel(path: string[]): string {
  const own = LABELS[path.join('.')];
  if (own) return own;
  return path
    .filter((part, i) => i === path.length - 1 || !SILENT.has(part))
    .map((part) =>
      part
        .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
        .replace(/([A-Z])([A-Z][a-z])/g, '$1 $2')
        .split(/[\s-]+/)
        .map((word) => WORDS[word.toLowerCase()] ?? word.charAt(0).toUpperCase() + word.slice(1))
        .join(' '),
    )
    .join(' / ');
}

/** Every value of the spec with its path; lists of plain values are one value. */
export function settingsOf(value: unknown, path: string[] = []): Array<[string[], string]> {
  if (value === undefined || value === null || value === '') return [];
  if (typeof value === 'boolean') return [[path, value ? 'On' : 'Off']];
  if (Array.isArray(value)) {
    if (value.every((entry) => typeof entry !== 'object')) {
      return value.length > 0 ? [[path, value.join(', ')]] : [];
    }
    return value.flatMap((entry, i) => settingsOf(entry, [...path, String(i + 1)]));
  }
  if (typeof value === 'object') {
    return Object.entries(value as Spec).flatMap(([key, entry]) => {
      // The value of a request header is often a token.
      if (path[path.length - 1] === 'headers' && (entry as Spec)?.value) {
        return [[[...path, key], 'Set']] as Array<[string[], string]>;
      }
      return settingsOf(entry, [...path, key]);
    });
  }
  return [[path, String(value)]];
}

/** All settings of the cluster configuration that have a value. */
export default function ConfigOverview({ spec }: { spec: Spec }) {
  const known = SECTIONS.flatMap((section) => section.keys);
  const others = Object.keys(spec).filter((key) => !known.includes(key));
  const sections = others.length > 0 ? [...SECTIONS, { title: 'Other', keys: others }] : SECTIONS;

  return (
    <div className="px-6 py-5 space-y-6">
      {sections.map(({ title, keys }) => {
        const settings = keys.flatMap((key) => settingsOf(spec[key], [key]));
        return (
          <section key={title}>
            <h3 className="text-xs font-display font-semibold text-stone-500 mb-2">{title}</h3>
            {settings.length === 0 ? (
              <p className="text-sm text-stone-400">Defaults</p>
            ) : (
              <dl className="rounded-lg border border-stone-200 divide-y divide-stone-100">
                {settings.map(([path, value]) => (
                  <div key={path.join('.')} className="grid grid-cols-1 sm:grid-cols-3 gap-x-4 gap-y-0.5 px-4 py-2">
                    <dt className="text-xs text-stone-500">{settingLabel(path)}</dt>
                    <dd className="sm:col-span-2 text-xs text-stone-700 font-mono break-all">{/Seconds/.test(path[path.length - 1]) ? seconds(value) : value}</dd>
                  </div>
                ))}
              </dl>
            )}
          </section>
        );
      })}
    </div>
  );
}
