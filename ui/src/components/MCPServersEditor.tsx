import type { MCPServerInput } from '../api/client';
import { list } from '../forms/spec';
import { specFields } from '../forms/specFields';
import ItemEditorTable from './ItemEditorTable';

const NAME_RE = /^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$/;

/** An MCP server while it is edited: variables as NAME=value. */
interface Row {
  name: string;
  package: string;
  args: string[];
  env: string[];
}

const toRow = (s: MCPServerInput): Row => ({
  name: s.name,
  package: s.package,
  args: s.args ?? [],
  env: Object.entries(s.env ?? {}).map(([k, v]) => `${k}=${v}`),
});

const toInput = (r: Row): MCPServerInput => ({
  name: r.name.trim(),
  package: r.package.trim(),
  args: list(r.args),
  env: r.env.length > 0 ? Object.fromEntries(r.env.map((e) => [e.slice(0, e.indexOf('=')).trim(), e.slice(e.indexOf('=') + 1)])) : undefined,
});

interface MCPServersEditorProps {
  items: MCPServerInput[];
  onChange: (items: MCPServerInput[]) => void;
}

/** MCP servers from the npm registry. */
export default function MCPServersEditor({ items, onChange }: MCPServersEditorProps) {
  return (
    <ItemEditorTable<Row>
      items={items.map(toRow)}
      onChange={(rows) => onChange(rows.map(toInput))}
      columns={[
        { key: 'name', header: 'Name', render: (r) => <span className="font-mono">{r.name}</span> },
        { key: 'package', header: 'Package', render: (r) => <span className="font-mono text-xs">{r.package}</span> },
        { key: 'args', header: 'Arguments', render: (r) => <span className="font-mono text-xs">{r.args.join(' ') || '—'}</span> },
      ]}
      addLabel="Add MCP Server"
      itemLabel="MCP server"
      createDraft={() => ({ name: '', package: '', args: [], env: [] })}
      validateDraft={(draft, index, rows) => {
        const name = draft.name.trim();
        const variable = draft.env.find((e) => e.indexOf('=') < 1);
        return [
          ...(name ? [] : ['Name is required.']),
          ...(name && !NAME_RE.test(name) ? ['Letters, digits, hyphens and underscores, maximum 63 characters.'] : []),
          ...(rows.some((r, i) => i !== index && r.name === name) ? ['The name is already in use.'] : []),
          ...(draft.package.trim() ? [] : ['Package is required.']),
          ...(variable ? [`"${variable}": write it as NAME=value.`] : []),
        ];
      }}
      renderEditor={(draft, setDraft) => {
        const f = specFields({ spec: draft, onChange: setDraft, idPrefix: 'mcp-' });
        return (
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            {f.code({ path: 'name', label: 'Name', required: true, placeholder: 'filesystem' })}
            {f.code({ path: 'package', label: 'Package', required: true, hint: 'npm package, optionally with a pinned version.', placeholder: '@modelcontextprotocol/server-filesystem' })}
            {f.list({ path: 'args', label: 'Arguments', hint: 'Arguments in the specified order.', placeholder: '--port=8080', addLabel: 'Add Argument' })}
            {f.list({ path: 'env', label: 'Variables', hint: 'Secrets must be configured under Credentials.', placeholder: 'LOG_LEVEL=info', addLabel: 'Add Variable' })}
          </div>
        );
      }}
    />
  );
}
