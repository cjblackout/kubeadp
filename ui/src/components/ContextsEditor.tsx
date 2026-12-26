import type { ContextItem, ProjectRepoSpec } from '../api/client';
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
  Text: { label: 'Text', field: 'text', hint: 'Inline text.' },
  ConfigMap: { label: 'ConfigMap', field: 'configMap', hint: 'A single key as a file or all keys as a directory.' },
  Git: { label: 'Git Repository', field: 'git', hint: 'Read-only files of a repository.' },
  URL: { label: 'URL', field: 'url', hint: 'Web page or file, retrieved before the start.' },
  Skill: { label: 'Skills', field: 'skill', hint: 'Directories with a SKILL.md file from a repository.' },
  Runtime: { label: 'Platform Description', field: 'runtime', hint: 'Adds an explanation of agents, jobs and worktrees to the prompt.' },
};

const EMPTY: Record<string, Partial<ContextItem>> = {
  Text: { text: '' },
  ConfigMap: { configMap: { name: '' } },
  Git: { git: { repository: '' } },
  URL: { url: { source: '' } },
  Skill: { skill: { repository: '' } },
  Runtime: { runtime: {} },
};

/** A repository of a project stands in the list of its contexts; it has a list of its own in the spec. */
const WORKING_REPOSITORY = 'Repository';
type Entry = ContextItem & { baseBranch?: string };

const typesOf = (project: boolean): typeof TYPES =>
  project
    ? {
        [WORKING_REPOSITORY]: { label: 'Git Repository', field: 'git', hint: 'Working repository. Each job uses a separate worktree.' },
        ...TYPES,
        Git: { ...TYPES.Git, label: 'Git Repository (Read-Only)' },
      }
    : TYPES;

/** "https://example.org/org/Web_App.git" is called "web-app". */
const repositoryName = (repository = '') =>
  (repository.trim().replace(/\/+$/, '').replace(/\.git$/, '').split(/[/:]/).pop() ?? '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63);

const nameOf = (entry: Entry) => entry.name?.trim() || repositoryName(entry.git?.repository);

const toRepository = ({ name, description, git, baseBranch }: Entry): ProjectRepoSpec => ({
  ...pruned({ description, baseBranch }),
  name: nameOf({ name, git } as Entry),
  git: { ...pruned(git), repository: git?.repository ?? '' },
});

function validateRepository(entry: Entry, editingIndex: number | null, entries: Entry[]): string[] {
  const name = nameOf(entry);
  const taken = entries.some((other, i) => i !== editingIndex && other.type === WORKING_REPOSITORY && other.name === name);
  return [
    ...(entry.git?.repository?.trim() ? [] : ['Repository is required.']),
    ...(name && !DNS_LABEL_RE.test(name) ? ['Lowercase letters, digits and hyphens.'] : []),
    ...(taken ? [`A context named "${name}" already exists.`] : []),
  ];
}

/** What keeps a context from being added. */
export function validateContextDraft(ctx: ContextItem, editingIndex: number | null, existing: ContextItem[]): string[] {
  const errors: string[] = [];
  const name = ctx.name?.trim();
  if (name && existing.some((other, i) => i !== editingIndex && other.name?.trim() === name)) {
    errors.push(`A context named "${name}" already exists.`);
  }
  if (name && (name.length > 63 || !DNS_LABEL_RE.test(name))) {
    errors.push('Lowercase letters, digits and hyphens, maximum 63 characters.');
  }
  if (ctx.mountPath?.includes('..')) errors.push('Path must not contain "..".');
  if (ctx.type === 'Text' && !ctx.text?.trim()) errors.push('Text is required.');
  if (ctx.type === 'ConfigMap' && !ctx.configMap?.name?.trim()) errors.push('ConfigMap is required.');
  if (ctx.type === 'Git' && !ctx.git?.repository?.trim()) errors.push('Repository is required.');
  if (ctx.type === 'Git' && !ctx.mountPath?.trim()) errors.push('Path is required.');
  if (ctx.type === 'URL' && !HTTP_URL_RE.test(ctx.url?.source?.trim() ?? '')) {
    errors.push('The URL must start with http:// or https://.');
  }
  if (ctx.type === 'Skill' && !ctx.skill?.repository?.trim()) errors.push('Repository is required.');
  for (const skill of ctx.skill?.names ?? []) {
    if (skill.length > 253 || !SKILL_NAME_RE.test(skill)) errors.push(`"${skill}" is not a valid directory name.`);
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
  /** The working repositories of a project, shown in the same list. */
  repositories?: { items: ProjectRepoSpec[]; onChange: (next: ProjectRepoSpec[]) => void };
}

/** What an agent reads: text, files, pages, repositories and skills; in a project also what it works on. */
export default function ContextsEditor({ items, onChange, namespace, repositories }: ContextsEditorProps) {
  const types = typesOf(!!repositories);
  const entries: Entry[] = [...(repositories?.items ?? []).map((repo) => ({ ...repo, type: WORKING_REPOSITORY })), ...items];
  const isRepository = (entry: Entry) => entry.type === WORKING_REPOSITORY;
  return (
    <ItemEditorTable<Entry>
      items={entries}
      onChange={(next) => {
        repositories?.onChange(next.filter(isRepository).map(toRepository));
        onChange(next.filter((entry) => !isRepository(entry)).map(({ baseBranch: _repositoryOnly, ...item }) => item));
      }}
      addLabel="Add Context"
      itemLabel="context"
      createDraft={() => (repositories ? { type: WORKING_REPOSITORY, ...EMPTY.Git } : { type: 'Text', ...EMPTY.Text })}
      validateDraft={(draft, index, all) =>
        isRepository(draft)
          ? validateRepository(draft, index, all)
          : // A repository may have the name of a context, and its place in the list does not count.
            validateContextDraft(draft, index, all.map((other) => (isRepository(other) ? { ...other, name: '' } : other)))
      }
      columns={[
        { key: 'name', header: 'Name', render: (c, i) => c.name || <span className="text-stone-500">Context {i + 1}</span> },
        { key: 'type', header: 'Type', render: (c) => types[c.type]?.label ?? c.type },
        { key: 'source', header: 'Content', className: 'max-w-xs truncate font-mono text-xs', render: source },
        {
          key: 'target',
          header: 'Available As',
          render: (c) =>
            isRepository(c) ? 'Worktree' : c.mountPath ? <span className="font-mono text-xs">{c.mountPath}</span> : c.type === 'Skill' ? 'Skill' : 'Prompt',
        },
      ]}
      renderEditor={(draft, setDraft) => {
        const f = specFields({ spec: draft, onChange: setDraft, namespace, idPrefix: 'context-' });
        return (
          <div className="space-y-4">
            <div className={grid}>
              <FormField id="context-type" label="Type" hint={types[draft.type]?.hint}>
                <Select
                  id="context-type"
                  value={draft.type}
                  onChange={(type) =>
                    setDraft({ name: draft.name, description: draft.description, mountPath: draft.mountPath, type, ...EMPTY[type === WORKING_REPOSITORY ? 'Git' : type] })
                  }
                  options={Object.entries(types).map(([value, { label }]) => ({ value, label }))}
                />
              </FormField>
              {f.code({
                path: 'name',
                label: 'Name',
                hint: isRepository(draft) ? 'Identifies the context in jobs.' : 'Optional.',
                placeholder: isRepository(draft) ? repositoryName(draft.git?.repository) || 'web-app' : 'coding-rules',
              })}
              {draft.type === 'Text' &&
                f.area({ path: 'text', label: 'Text', required: true, rows: 5, placeholder: 'All dates are in UTC.', className: 'sm:col-span-2' })}
              {draft.type === 'ConfigMap' && (
                <>
                  {f.reference({ path: 'configMap.name', label: 'ConfigMap', required: true, kind: 'configmap' })}
                  {f.key({ path: 'configMap', kind: 'configmap', emptyLabel: 'All Keys', example: 'rules.md' })}
                </>
              )}
              {(draft.type === 'Git' || isRepository(draft)) && gitSourceFields(f, 'git', 'https://example.org/org/repo.git')}
              {isRepository(draft) &&
                f.code({ path: 'baseBranch', label: 'Base Branch', hint: 'Base of new jobs. Default: the default branch of the repository.', placeholder: 'main' })}
              {draft.type === 'Skill' && gitSourceFields(f, 'skill', 'https://example.org/org/skills.git')}
              {draft.type === 'URL' && (
                <>
                  {f.code({ path: 'url.source', label: 'URL', required: true, placeholder: 'https://example.org/doc.md', className: 'sm:col-span-2' })}
                  {f.reference({ path: 'url.secretRef.name', label: 'Authentication Secret', hint: 'Secret with the key token, or with username and password, for protected URLs.', kind: 'secret' })}
                </>
              )}
              {draft.type !== 'Runtime' &&
                !isRepository(draft) &&
                draft.type !== 'Skill' &&
                f.code({
                  path: 'mountPath',
                  label: 'Path',
                  required: draft.type === 'Git',
                  hint: draft.type === 'Git' ? 'Relative to the workspace or absolute.' : 'Target file. Default: included in the prompt.',
                  placeholder: draft.type === 'Git' ? 'reference/app' : 'docs/rules.md',
                })}
            </div>
            {draft.type === 'ConfigMap' && f.check({ path: 'configMap.optional', label: 'Optional Reference' })}
            {(draft.type === 'Git' || isRepository(draft)) && (
              <AdvancedPart id="context-git-advanced" setCount={gitRareCount(f, 'git')}>
                <div className="space-y-4">
                  <div className={grid}>{gitCloneFields(f, 'git', 'Restricts the checkout to this directory. Default: the complete repository.')}</div>
                  {gitSyncFields(f, 'git')}
                </div>
              </AdvancedPart>
            )}
            {draft.type === 'Skill' && (
              <AdvancedPart id="context-skill-advanced" setCount={gitRareCount(f, 'skill', ['path', 'names', 'depth', 'recurseSubmodules'])}>
                <div className="space-y-4">
                  {f.list({ path: 'skill.names', label: 'Selected Skills', hint: 'Directory names. Default: all skills.', placeholder: 'code-review', addLabel: 'Add Skill Directory' })}
                  <div className={grid}>{gitCloneFields(f, 'skill', 'Directory that contains the skills. Default: the complete repository.')}</div>
                </div>
              </AdvancedPart>
            )}
            {draft.type === 'URL' && (
              <AdvancedPart id="context-url-advanced" setCount={f.count('url.timeout', 'url.headers', 'url.insecureSkipTLSVerify')}>
                <div className="space-y-4">
                  <div className={grid}>
                    {f.duration({ path: 'url.timeout', label: 'Request Timeout', base: 'seconds' })}
                    <FormField id="context-url-headers" label="Request Headers" hint="Format: name=value. Must not contain secrets.">
                      <ListEditor
                        id="context-url-headers"
                        values={Object.entries(draft.url?.headers ?? {}).map(([k, v]) => `${k}=${v}`)}
                        onChange={(headers) =>
                          f.set('url.headers', Object.fromEntries(headers.map((h) => [h.slice(0, h.indexOf('=')).trim(), h.slice(h.indexOf('=') + 1)])))
                        }
                        validate={(h) => (h.indexOf('=') > 0 ? null : 'Required format: name=value.')}
                        placeholder="Accept=text/markdown"
                        addLabel="Add Header"
                        mono
                      />
                    </FormField>
                  </div>
                  {f.check({ path: 'url.insecureSkipTLSVerify', label: 'Skip Certificate Verification', hint: 'Insecure. The content can be modified in transit.' })}
                </div>
              </AdvancedPart>
            )}
            {f.text({ path: 'description', label: 'Description', hint: 'Purpose of the context. Optional.' })}
          </div>
        );
      }}
    />
  );
}
