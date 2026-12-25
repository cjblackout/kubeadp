import React from 'react';
import { AssemblySkillInput } from '../api/client';
import ItemEditorTable, { ItemEditorColumn } from './ItemEditorTable';
import ListEditor from './ListEditor';
import Checkbox from './Checkbox';
import { AdvancedPart, countSet } from './FormShell';

const SKILL_NAME_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;
const SKILL_DIR_RE = /^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?$/;

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

/** Serializes a skill draft, dropping empty optional fields. */
export function cleanSkill(skill: AssemblySkillInput): AssemblySkillInput {
  const git = skill.git ?? { repository: '' };
  const names = (git.names ?? []).map((n) => n.trim()).filter(Boolean);
  return {
    name: skill.name.trim(),
    git: {
      repository: git.repository.trim(),
      ref: git.ref?.trim() || undefined,
      path: git.path?.trim() || undefined,
      names: names.length > 0 ? names : undefined,
      depth: git.depth,
      recurseSubmodules: git.recurseSubmodules || undefined,
      secretRef: git.secretRef?.name?.trim() ? { name: git.secretRef.name.trim() } : undefined,
    },
  };
}

export interface SkillsEditorProps {
  items: AssemblySkillInput[];
  onChange: (items: AssemblySkillInput[]) => void;
}

/** Table editor for skill sources (Git repositories containing SKILL.md folders). */
export default function SkillsEditor({ items, onChange }: SkillsEditorProps) {
  const columns: ItemEditorColumn<AssemblySkillInput>[] = [
    { key: 'name', header: 'Name', render: (s) => <span className="font-mono">{s.name}</span> },
    {
      key: 'repository',
      header: 'Repository',
      render: (s) => <span className="font-mono">{s.git?.repository}</span>,
    },
    {
      key: 'ref',
      header: 'Ref',
      render: (s) => <span className="font-mono">{s.git?.ref || 'default'}</span>,
    },
  ];

  return (
    <ItemEditorTable<AssemblySkillInput>
      items={items}
      columns={columns}
      emptyText="No skills. Add a Git repository containing SKILL.md folders."
      addLabel="Add Skill"
      itemLabel="skill"
      createDraft={() => ({ name: '', git: { repository: '' } })}
      cloneItem={(s) => cleanSkill(s)}
      validateDraft={(draft) => {
        const errs: string[] = [];
        const name = draft.name.trim();
        if (!name) {
          errs.push('Name is required.');
        } else if (!SKILL_NAME_RE.test(name) || name.length > 63) {
          errs.push('Name must be a lowercase DNS label of at most 63 characters.');
        }
        if (!draft.git?.repository?.trim()) {
          errs.push('Repository is required.');
        }
        (draft.git?.names ?? []).forEach((n) => {
          const v = n.trim();
          if (!v || v.length > 253 || !SKILL_DIR_RE.test(v)) {
            errs.push(`Invalid skill directory name "${n}"`);
          }
        });
        if (draft.git?.depth !== undefined && draft.git.depth < 0) {
          errs.push('Depth must be 0 or greater.');
        }
        return errs;
      }}
      onChange={(next) => onChange(next.map(cleanSkill))}
      renderEditor={(draft, setDraft) => {
        const git = draft.git ?? { repository: '' };
        const setGit = (patch: Partial<NonNullable<AssemblySkillInput['git']>>) =>
          setDraft({ ...draft, git: { ...git, ...patch } });
        return (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className={labelClass}>Name</label>
                <input
                  type="text"
                  value={draft.name}
                  onChange={(e) => setDraft({ ...draft, name: e.target.value })}
                  placeholder="team-skills"
                  className={monoInputClass}
                />
              </div>
              <div>
                <label className={labelClass}>Repository</label>
                <input
                  type="text"
                  value={git.repository}
                  onChange={(e) => setGit({ repository: e.target.value })}
                  placeholder="https://example.org/org/skills.git"
                  className={monoInputClass}
                />
              </div>
            </div>
            <AdvancedPart
              id="skill-advanced"
              setCount={countSet(git.ref, git.path, git.depth, git.recurseSubmodules, git.names, git.secretRef)}
            >
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div>
                  <label className={labelClass}>Ref</label>
                  <input
                    type="text"
                    value={git.ref ?? ''}
                    onChange={(e) => setGit({ ref: e.target.value })}
                    placeholder="main"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Path</label>
                  <input
                    type="text"
                    value={git.path ?? ''}
                    onChange={(e) => setGit({ path: e.target.value })}
                    placeholder="skills/ (optional)"
                    className={monoInputClass}
                  />
                </div>
                <div>
                  <label className={labelClass}>Depth</label>
                  <input
                    type="number"
                    min={0}
                    value={git.depth ?? ''}
                    onChange={(e) =>
                      setGit({ depth: e.target.value === '' ? undefined : Number(e.target.value) })
                    }
                    placeholder="1"
                    className={monoInputClass}
                  />
                </div>
                <div className="flex items-end pb-1.5">
                  <Checkbox
                    checked={Boolean(git.recurseSubmodules)}
                    onChange={(checked) => setGit({ recurseSubmodules: checked })}
                    label="Recurse Submodules"
                  />
                </div>
                <div className="sm:col-span-2">
                  <label className={labelClass}>Skill Directory Names</label>
                  <ListEditor
                    values={git.names ?? []}
                    onChange={(names) => setGit({ names: names.length > 0 ? names : undefined })}
                    placeholder="frontend-design"
                    addLabel="Add Directory"
                    mono
                  />
                  <p className="mt-1 text-xs text-stone-400">
                    Leave empty to include every skill under the path.
                  </p>
                </div>
                <div className="sm:col-span-2">
                  <label className={labelClass}>Credential</label>
                  <input
                    type="text"
                    value={git.secretRef?.name ?? ''}
                    onChange={(e) => setGit({ secretRef: e.target.value ? { name: e.target.value } : undefined })}
                    placeholder="git secret name (optional)"
                    className={monoInputClass}
                  />
                </div>
              </div>
            </AdvancedPart>
          </div>
        );
      }}
    />
  );
}
