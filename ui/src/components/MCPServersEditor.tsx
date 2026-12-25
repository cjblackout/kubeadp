import React from 'react';
import { MCPServerInput } from '../api/client';
import { AdvancedPart, countSet } from './FormShell';
import ItemEditorTable, { ItemEditorColumn } from './ItemEditorTable';

const MCP_NAME_RE = /^[a-zA-Z0-9][a-zA-Z0-9_-]*$/;

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

/** Form row for an MCP server; args and env are edited as text. */
export interface MCPServerRow {
  name: string;
  pkg: string;
  args: string;
  env: string;
}

export function mcpRowToInput(row: MCPServerRow): MCPServerInput {
  const args = row.args.split(',').map((a) => a.trim()).filter(Boolean);
  let env: Record<string, string> | undefined;
  if (row.env.trim()) {
    try {
      const parsed = JSON.parse(row.env);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        env = Object.fromEntries(
          Object.entries(parsed).map(([k, v]) => [k, String(v)]),
        );
      }
    } catch {
      // Invalid JSON is rejected by validateDraft; drop it on conversion.
    }
  }
  return {
    name: row.name.trim(),
    package: row.pkg.trim(),
    args: args.length > 0 ? args : undefined,
    env: env && Object.keys(env).length > 0 ? env : undefined,
  };
}

export function mcpInputToRow(input: MCPServerInput): MCPServerRow {
  return {
    name: input.name,
    pkg: input.package,
    args: (input.args ?? []).join(', '),
    env: input.env && Object.keys(input.env).length > 0 ? JSON.stringify(input.env, null, 2) : '',
  };
}

export function mcpRowsToInputs(rows: MCPServerRow[]): MCPServerInput[] {
  return rows.map(mcpRowToInput);
}

export function mcpInputsToRows(inputs: MCPServerInput[]): MCPServerRow[] {
  return inputs.map(mcpInputToRow);
}

export interface MCPServersEditorProps {
  items: MCPServerInput[];
  onChange: (items: MCPServerInput[]) => void;
}

/** Table editor for MCP servers installed from the npm registry. */
export default function MCPServersEditor({ items, onChange }: MCPServersEditorProps) {
  const rows = React.useMemo(() => mcpInputsToRows(items), [items]);

  const columns: ItemEditorColumn<MCPServerRow>[] = [
    { key: 'name', header: 'Name', render: (r) => <span className="font-mono">{r.name}</span> },
    { key: 'package', header: 'Package', render: (r) => <span className="font-mono">{r.pkg}</span> },
    {
      key: 'args',
      header: 'Arguments',
      render: (r) =>
        r.args ? (
          <span className="font-mono text-xs">{r.args}</span>
        ) : (
          <span className="text-stone-400">—</span>
        ),
    },
  ];

  return (
    <ItemEditorTable<MCPServerRow>
      items={rows}
      columns={columns}
      emptyText="No MCP servers. Add a package to wire one into every engine."
      addLabel="Add MCP Server"
      itemLabel="mcp server"
      createDraft={() => ({ name: '', pkg: '', args: '', env: '' })}
      cloneItem={(r) => ({ ...r })}
      validateDraft={(draft) => {
        const errs: string[] = [];
        const name = draft.name.trim();
        if (!name) {
          errs.push('Name is required.');
        } else if (!MCP_NAME_RE.test(name) || name.length > 63) {
          errs.push('Name must be 1-63 characters: letters, digits, - and _.');
        }
        if (!draft.pkg.trim()) {
          errs.push('Package is required.');
        }
        if (draft.env.trim()) {
          try {
            const parsed = JSON.parse(draft.env);
            if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
              errs.push('Env must be a JSON object.');
            }
          } catch {
            errs.push('Env must be valid JSON.');
          }
        }
        return errs;
      }}
      onChange={(next) => onChange(mcpRowsToInputs(next))}
      renderEditor={(draft, setDraft) => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label className={labelClass}>Name</label>
              <input
                type="text"
                value={draft.name}
                onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                placeholder="my-server"
                className={monoInputClass}
              />
            </div>
            <div>
              <label className={labelClass}>Package</label>
              <input
                type="text"
                value={draft.pkg}
                onChange={(e) => setDraft({ ...draft, pkg: e.target.value })}
                placeholder="npm package specifier"
                className={monoInputClass}
              />
            </div>
          </div>
          <AdvancedPart id="mcp-server-advanced" setCount={countSet(draft.args, draft.env)}>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className={labelClass}>Arguments</label>
                <input
                  type="text"
                  value={draft.args}
                  onChange={(e) => setDraft({ ...draft, args: e.target.value })}
                  placeholder="comma-separated, e.g. --port=8080"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label className={labelClass}>Env (JSON)</label>
                <input
                  type="text"
                  value={draft.env}
                  onChange={(e) => setDraft({ ...draft, env: e.target.value })}
                  placeholder='{"KEY": "value"}'
                  className={monoInputClass}
                />
              </div>
            </div>
          </AdvancedPart>
        </div>
      )}
    />
  );
}
