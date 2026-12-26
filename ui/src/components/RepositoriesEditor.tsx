import type { ProjectRepoSpec } from '../api/client';
import { pruned, specFields } from '../forms/specFields';
import { AdvancedPart } from './FormShell';
import { gitCloneFields, gitRareCount, gitSourceFields, gitSyncFields } from './GitSourceFields';
import ItemEditorTable from './ItemEditorTable';

const DNS_LABEL_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

/** "https://example.org/org/Web_App.git" is called "web-app". */
const nameOf = (repository: string) =>
  (repository.trim().replace(/\/+$/, '').replace(/\.git$/, '').split(/[/:]/).pop() ?? '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63);

export const cleanRepository = (repo: ProjectRepoSpec): ProjectRepoSpec => ({
  ...pruned({ ...repo, name: repo.name.trim() || nameOf(repo.git.repository) }),
  name: repo.name.trim() || nameOf(repo.git.repository),
  git: { repository: '', ...pruned(repo.git) },
});

interface RepositoriesEditorProps {
  items: ProjectRepoSpec[];
  onChange: (items: ProjectRepoSpec[]) => void;
  namespace: string;
}

/** The repositories jobs and sessions of a project work in. */
export default function RepositoriesEditor({ items, onChange, namespace }: RepositoriesEditorProps) {
  return (
    <ItemEditorTable<ProjectRepoSpec>
      items={items}
      onChange={(next) => onChange(next.map(cleanRepository))}
      columns={[
        { key: 'name', header: 'Name', render: (r) => <span className="font-mono">{r.name}</span> },
        { key: 'repository', header: 'Repository', render: (r) => <span className="font-mono text-xs">{r.git.repository}</span> },
        {
          key: 'base',
          header: 'Jobs Start From',
          render: (r) => (r.baseBranch ? <span className="font-mono text-xs">{r.baseBranch}</span> : 'Default branch'),
        },
      ]}
      addLabel="Add Repository"
      itemLabel="repository"
      createDraft={() => ({ name: '', git: { repository: '' } })}
      validateDraft={(draft, index, repos) => {
        const name = draft.name.trim() || nameOf(draft.git.repository);
        return [
          ...(draft.git.repository.trim() ? [] : ['Repository is required.']),
          ...(name && !DNS_LABEL_RE.test(name) ? ['Name: lowercase letters, digits and hyphens.'] : []),
          ...(repos.some((r, i) => i !== index && r.name === name) ? [`A repository named "${name}" already exists.`] : []),
        ];
      }}
      renderEditor={(draft, setDraft) => {
        const f = specFields({ spec: draft, onChange: setDraft, namespace, idPrefix: 'repo-' });
        return (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              {gitSourceFields(f, 'git', 'https://example.org/org/repo.git')}
              {f.code({ path: 'name', label: 'Name', hint: 'Jobs choose the repository by it.', placeholder: nameOf(draft.git.repository) || 'repo' })}
              {f.code({ path: 'baseBranch', label: 'Jobs Start From', hint: 'Branch for jobs that name none. Empty: the default branch.', placeholder: 'main' })}
            </div>
            <AdvancedPart id="repository-advanced" setCount={gitRareCount(f, 'git') + f.count('description')}>
              <div className="space-y-4">
                {gitSyncFields(f, 'git')}
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  {gitCloneFields(f, 'git', 'Only this folder. Empty: the whole repository.')}
                </div>
                {f.text({ path: 'description', label: 'Description', hint: 'Optional.' })}
              </div>
            </AdvancedPart>
          </div>
        );
      }}
    />
  );
}
