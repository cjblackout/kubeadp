import React from 'react';
import { RunEffectiveSettings, RunSettingEntry } from '../api/client';

interface EffectiveRow {
  name: string;
  type: string;
  source: string;
}

function originLabel(origin: string): string {
  const labels: Record<string, string> = {
    job: 'Job',
    session: 'Session',
    project: 'Project',
    agent: 'Agent',
    config: 'Config',
  };
  return labels[origin] ?? origin;
}

function rowsFrom(effective: RunEffectiveSettings): EffectiveRow[] {
  const rows: EffectiveRow[] = [];
  if (effective.grantsOrigin) {
    rows.push({ name: 'Sandbox Grants', type: 'Grants', source: originLabel(effective.grantsOrigin) });
  }
  const add = (type: string, entries?: RunSettingEntry[]) => {
    for (const e of entries ?? []) {
      rows.push({ name: e.name, type, source: originLabel(e.origin) });
    }
  };
  add('Credential', effective.credentials);
  add('Context', effective.contexts);
  add('Skill', effective.skills);
  add('MCP Server', effective.mcpServers);
  return rows;
}

/**
 * Table of the effective settings of one run (Job or Agent Session) and the
 * layer each value comes from (status.effective). Renders nothing when the
 * run has no effective settings reported.
 */
export default function EffectiveSettingsPanel({ effective }: { effective?: RunEffectiveSettings }) {
  const rows = effective ? rowsFrom(effective) : [];
  if (rows.length === 0) return null;

  return (
    <div>
      <h3 className="text-xs font-display font-semibold text-stone-500 mb-3">Effective Settings</h3>
      <div className="overflow-x-auto rounded-lg border border-stone-200 bg-white">
        <table className="w-full text-sm">
          <thead>
            <tr className="bg-stone-50 text-left">
              <th scope="col" className="px-4 py-2.5 text-xs font-display font-semibold text-stone-500">Name</th>
              <th scope="col" className="px-4 py-2.5 text-xs font-display font-semibold text-stone-500">Type</th>
              <th scope="col" className="px-4 py-2.5 text-xs font-display font-semibold text-stone-500">Source</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-stone-100">
            {rows.map((row, i) => (
              <tr key={`${row.type}-${row.name}-${i}`}>
                <td className="px-4 py-2 font-mono text-xs text-stone-800">{row.name}</td>
                <td className="px-4 py-2 text-stone-700">{row.type}</td>
                <td className="px-4 py-2 text-stone-700">{row.source}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
