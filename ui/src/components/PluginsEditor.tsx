import type { AssemblyPluginInput } from '../api/client';
import { jsonObjectError, list } from '../forms/spec';
import { monoInputClass } from '../lib/formStyles';
import FormField from './FormField';
import ItemEditorTable from './ItemEditorTable';
import Select from './Select';

export interface PluginRow {
  /** The stored entry, so that fields this editor does not show are kept. */
  source?: AssemblyPluginInput;
  name: string;
  target: 'server' | 'tui';
  options: string;
}

const TARGETS = [
  { value: 'server', label: 'Jobs and sessions' },
  { value: 'tui', label: 'Terminal of a session' },
];

export const pluginRows = (plugins: AssemblyPluginInput[] = []): PluginRow[] =>
  plugins.map((p) => ({
    source: p,
    name: p.name,
    target: p.target === 'tui' ? 'tui' : 'server',
    options: p.options ? JSON.stringify(p.options, null, 2) : '',
  }));

export const pluginSpecs = (rows: PluginRow[]): AssemblyPluginInput[] | undefined =>
  list(
    rows.map((p) => ({
      ...p.source,
      name: p.name.trim(),
      target: p.target,
      options: p.options.trim() ? JSON.parse(p.options) : undefined,
    })),
  );

/** OpenCode plugins from the npm registry. */
export default function PluginsEditor({ items, onChange }: { items: PluginRow[]; onChange: (items: PluginRow[]) => void }) {
  return (
    <ItemEditorTable<PluginRow>
      items={items}
      onChange={onChange}
      columns={[
        { key: 'name', header: 'Package', render: (p) => <span className="font-mono">{p.name}</span> },
        { key: 'target', header: 'Loaded In', render: (p) => TARGETS.find((t) => t.value === p.target)?.label },
      ]}
      createDraft={() => ({ name: '', target: 'server', options: '' })}
      validateDraft={(d) => {
        const options = jsonObjectError(d.options, 'Options');
        return [...(d.name.trim() ? [] : ['Package is required.']), ...(options ? [options] : [])];
      }}
      addLabel="Add Plugin"
      itemLabel="plugin"
      renderEditor={(draft, setDraft) => (
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
          <FormField id="plugin-name" label="Package" required hint="npm package, with a version if it has to stay the same.">
            <input
              id="plugin-name"
              type="text"
              value={draft.name}
              onChange={(e) => setDraft({ ...draft, name: e.target.value })}
              placeholder="cc-safety-net@0.8.2"
              className={monoInputClass}
            />
          </FormField>
          <FormField id="plugin-target" label="Loaded In">
            <Select
              id="plugin-target"
              value={draft.target}
              onChange={(target) => setDraft({ ...draft, target: target as PluginRow['target'] })}
              options={TARGETS}
            />
          </FormField>
          <FormField id="plugin-options" label="Options" hint="JSON object, defined by the plugin. Optional." className="sm:col-span-2">
            <textarea
              id="plugin-options"
              rows={3}
              value={draft.options}
              onChange={(e) => setDraft({ ...draft, options: e.target.value })}
              placeholder='{"key": "value"}'
              className={monoInputClass}
            />
          </FormField>
        </div>
      )}
    />
  );
}
