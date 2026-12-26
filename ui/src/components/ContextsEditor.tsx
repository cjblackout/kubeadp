import type { ContextItem } from '../api/client';
import { pruned, specFields } from '../forms/specFields';
import { AdvancedPart } from './FormShell';
import { gitCloneFields, gitRareCount, gitSourceFields, gitSyncFields } from './GitSourceFields';
import FormField from './FormField';
import ItemEditorTable from './ItemEditorTable';
import ListEditor from './ListEditor';
import Select from './Select';

const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;
const HTTP_URL_RE = /^https?:\/\/.+$/;
const SKILL_NAME_RE = /^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?$/;
const grid = 'grid grid-cols-1 sm:grid-cols-2 gap-4';

/** Name, field in the spec and the purpose of each type, the most used first. */
const TYPES: Record<string, { label: string; field: keyof ContextItem; hint: string }> = {
  Text: { label: 'Text', field: 'text', hint: 'Notes that are written here.' },
  ConfigMap: { label: 'ConfigMap', field: 'configMap', hint: 'One key as a file, or all keys as a directory.' },
  Git: { label: 'Git Repository', field: 'git', hint: 'Files of a repository, to read.' },
  URL: { label: 'Web Address', field: 'url', hint: 'A page or file, fetched before the start.' },
  Skill: { label: 'Skills', field: 'skill', hint: 'SKILL.md folders of a repository.' },
  Runtime: { label: 'About This Platform', field: 'runtime', hint: 'Explains agents, jobs and worktrees to the agent.' },
};

const EMPTY: Record<string, Partial<ContextItem>> = {
  Text: { text: '' },
  ConfigMap: { configMap: { name: '' } },
  Git: { git: { repository: '' } },
  URL: { url: { source: '' } },
  Skill: { skill: { repository: '' } },
  Runtime: { runtime: {} },
};

/** What keeps a context from being added. */
export function validateContextDraft(ctx: ContextItem, editingIndex: number | null, existing: ContextItem[]): string[] {
  const errors: string[] = [];
  const name = ctx.name?.trim();
  if (name && existing.some((other, i) => i !== editingIndex && other.name?.trim() === name)) {
    errors.push(`A context named "${name}" already exists.`);
  }
  if (name && (name.length > 63 || !DNS_LABEL_RE.test(name))) {
    errors.push('Name: lowercase letters, digits and hyphens, at most 63.');
  }
  if (ctx.mountPath?.includes('..')) errors.push('Path must not contain "..".');
  if (ctx.type === 'Text' && !ctx.text?.trim()) errors.push('Text is required.');
  if (ctx.type === 'ConfigMap' && !ctx.configMap?.name?.trim()) errors.push('ConfigMap is required.');
  if (ctx.type === 'Git' && !ctx.git?.repository?.trim()) errors.push('Repository is required.');
  if (ctx.type === 'Git' && !ctx.mountPath?.trim()) errors.push('Path is required.');
  if (ctx.type === 'URL' && !HTTP_URL_RE.test(ctx.url?.source?.trim() ?? '')) {
    errors.push('Address must start with http:// or https://.');
  }
  if (ctx.type === 'Skill' && !ctx.skill?.repository?.trim()) errors.push('Repository is required.');
  for (const skill of ctx.skill?.names ?? []) {
    if (skill.length > 253 || !SKILL_NAME_RE.test(skill)) errors.push(`"${skill}" is not a folder name.`);
  }
  return errors;
}

function source(ctx: ContextItem): string {
  if (ctx.type === 'Text') return ctx.text ?? '';
  if (ctx.type === 'ConfigMap') return [ctx.configMap?.name, ctx.configMap?.key].filter(Boolean).join('/');
  return ctx.git?.repository ?? ctx.skill?.repository ?? ctx.url?.source ?? '';
}

/** The context as it stands in the spec: only the fields of its type, nothing empty. */
export function cleanContextItem(ctx: ContextItem): ContextItem {
  const { type, text, name, description, mountPath, fileMode } = ctx;
  const field = TYPES[type]?.field;
  const content =
    type === 'Text' ? { text } : type === 'Runtime' ? { runtime: {} } : field ? { [field]: pruned(ctx[field]) } : {};
  return { type, ...pruned({ name, description, mountPath, fileMode }), ...content };
}

interface ContextsEditorProps {
  items: ContextItem[];
  onChange: (next: ContextItem[]) => void;
  namespace?: string;
}

/** What an agent reads: text, files, pages, repositories and skills. */
export default function ContextsEditor({ items, onChange, namespace }: ContextsEditorProps) {
  return (
    <ItemEditorTable<ContextItem>
      items={items}
      onChange={onChange}
      addLabel="Add Context"
      itemLabel="context"
      createDraft={() => ({ type: 'Text', ...EMPTY.Text })}
      validateDraft={validateContextDraft}
      columns={[
        { key: 'name', header: 'Name', render: (c, i) => c.name || <span className="text-stone-500">Context {i + 1}</span> },
        { key: 'type', header: 'Type', render: (c) => TYPES[c.type]?.label ?? c.type },
        { key: 'source', header: 'Content', className: 'max-w-xs truncate font-mono text-xs', render: source },
        {
          key: 'target',
          header: 'Available As',
          render: (c) =>
            c.mountPath ? <span className="font-mono text-xs">{c.mountPath}</span> : c.type === 'Skill' ? 'Skill' : 'Part of the prompt',
        },
      ]}
      renderEditor={(draft, setDraft) => {
        const f = specFields({ spec: draft, onChange: setDraft, namespace, idPrefix: 'context-' });
        return (
          <div className="space-y-4">
            <div className={grid}>
              <FormField id="context-type" label="Type" hint={TYPES[draft.type]?.hint}>
                <Select
                  id="context-type"
                  value={draft.type}
                  onChange={(type) =>
                    setDraft({ name: draft.name, description: draft.description, mountPath: draft.mountPath, type, ...EMPTY[type] })
                  }
                  options={Object.entries(TYPES).map(([value, { label }]) => ({ value, label }))}
                />
              </FormField>
              {f.code({ path: 'name', label: 'Name', hint: 'Optional.', placeholder: 'coding-rules' })}
              {draft.type === 'Text' &&
                f.area({ path: 'text', label: 'Text', required: true, rows: 5, placeholder: 'All dates are in UTC.', className: 'sm:col-span-2' })}
              {draft.type === 'ConfigMap' && (
                <>
                  {f.reference({ path: 'configMap.name', label: 'ConfigMap', required: true, kind: 'configmap' })}
                  {f.code({ path: 'configMap.key', label: 'Key', hint: 'Empty: all keys.', placeholder: 'rules.md' })}
                </>
              )}
              {draft.type === 'Git' && gitSourceFields(f, 'git', 'https://example.org/org/repo.git')}
              {draft.type === 'Skill' && gitSourceFields(f, 'skill', 'https://example.org/org/skills.git')}
              {draft.type === 'URL' && (
                <>
                  {f.code({ path: 'url.source', label: 'Address', required: true, placeholder: 'https://example.org/doc.md', className: 'sm:col-span-2' })}
                  {f.reference({ path: 'url.secretRef.name', label: 'Sign-In', hint: 'Secret with a token, or username and password.', kind: 'secret' })}
                </>
              )}
              {draft.type !== 'Runtime' &&
                draft.type !== 'Skill' &&
                f.code({
                  path: 'mountPath',
                  label: 'Path',
                  required: draft.type === 'Git',
                  hint: draft.type === 'Git' ? 'In the workspace, or absolute.' : 'Saved there as a file. Empty: it becomes part of the prompt.',
                  placeholder: draft.type === 'Git' ? 'reference/app' : 'docs/rules.md',
                })}
            </div>
            {draft.type === 'ConfigMap' && f.check({ path: 'configMap.optional', label: 'Start Without It if It Is Missing' })}
            {draft.type === 'Git' && (
              <AdvancedPart id="context-git-advanced" setCount={gitRareCount(f, 'git')}>
                <div className="space-y-4">
                  <div className={grid}>{gitCloneFields(f, 'git', 'Only this folder. Empty: the whole repository.')}</div>
                  {gitSyncFields(f, 'git')}
                </div>
              </AdvancedPart>
            )}
            {draft.type === 'Skill' && (
              <AdvancedPart id="context-skill-advanced" setCount={gitRareCount(f, 'skill', ['path', 'names', 'depth', 'recurseSubmodules'])}>
                <div className="space-y-4">
                  {f.list({ path: 'skill.names', label: 'Only These Skills', hint: 'Folder names. Empty: every skill.', placeholder: 'code-review', addLabel: 'Add Skill Folder' })}
                  <div className={grid}>{gitCloneFields(f, 'skill', 'Where the skills are. Empty: the whole repository.')}</div>
                </div>
              </AdvancedPart>
            )}
            {draft.type === 'URL' && (
              <AdvancedPart id="context-url-advanced" setCount={f.count('url.timeout', 'url.headers', 'url.insecureSkipTLSVerify')}>
                <div className="space-y-4">
                  <div className={grid}>
                    {f.duration({ path: 'url.timeout', label: 'Give Up After', base: 'seconds' })}
                    <FormField id="context-url-headers" label="Request Headers" hint="Name=value. Not for secrets.">
                      <ListEditor
                        id="context-url-headers"
                        values={Object.entries(draft.url?.headers ?? {}).map(([k, v]) => `${k}=${v}`)}
                        onChange={(headers) =>
                          f.set('url.headers', Object.fromEntries(headers.map((h) => [h.slice(0, h.indexOf('=')).trim(), h.slice(h.indexOf('=') + 1)])))
                        }
                        validate={(h) => (h.indexOf('=') > 0 ? null : 'Write it as name=value.')}
                        placeholder="Accept=text/markdown"
                        addLabel="Add Header"
                        mono
                      />
                    </FormField>
                  </div>
                  {f.check({ path: 'url.insecureSkipTLSVerify', label: 'Accept an Invalid Certificate', hint: 'Anyone between can change the content.' })}
                </div>
              </AdvancedPart>
            )}
            {f.text({ path: 'description', label: 'Description', hint: 'Tells the agent what it is for. Optional.' })}
          </div>
        );
      }}
    />
  );
}
