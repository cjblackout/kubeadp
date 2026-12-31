import type { AssemblySkillInput } from '../api/client';
import { pruned, specFields } from '../forms/specFields';
import { AdvancedPart } from './FormShell';
import { gitCloneFields, gitRareCount, gitSourceFields } from './GitSourceFields';
import ItemEditorTable from './ItemEditorTable';

const SKILL_NAME_RE = /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/;
const SKILL_DIR_RE = /^[a-zA-Z0-9]([a-zA-Z0-9._-]*[a-zA-Z0-9])?$/;

/** The skill source as it stands in the spec, without empty fields. */
export const cleanSkill = (skill: AssemblySkillInput): AssemblySkillInput => ({
  name: skill.name.trim(),
  git: { repository: '', ...pruned(skill.git) },
});

interface SkillsEditorProps {
  items: AssemblySkillInput[];
  onChange: (items: AssemblySkillInput[]) => void;
  namespace?: string;
}

/** Git repositories with SKILL.md folders. */
export default function SkillsEditor({ items, onChange, namespace }: SkillsEditorProps) {
  return (
    <ItemEditorTable<AssemblySkillInput>
      items={items}
      columns={[
        { key: 'name', header: 'Name', render: (s) => <span className="font-mono">{s.name}</span> },
        { key: 'repository', header: 'Repository', render: (s) => <span className="font-mono text-xs">{s.git?.repository}</span> },
        { key: 'ref', header: 'Revision', render: (s) => (s.git?.ref ? <span className="font-mono text-xs">{s.git.ref}</span> : 'Default branch') },
      ]}
      addLabel="Add Skill"
      itemLabel="skill"
      createDraft={() => ({ name: '', git: { repository: '' } })}
      validateDraft={(draft) => {
        const name = draft.name.trim();
        return [
          ...(name ? [] : ['Name is required.']),
          ...(name && (!SKILL_NAME_RE.test(name) || name.length > 63) ? ['Lowercase letters, digits and hyphens, maximum 63 characters.'] : []),
          ...(draft.git?.repository?.trim() ? [] : ['Repository is required.']),
          ...(draft.git?.names ?? []).filter((n) => n.length > 253 || !SKILL_DIR_RE.test(n)).map((n) => `"${n}" is not a valid directory name.`),
        ];
      }}
      onChange={(next) => onChange(next.map(cleanSkill))}
      renderEditor={(draft, setDraft) => {
        const f = specFields({ spec: draft, onChange: setDraft, namespace, idPrefix: 'skill-' });
        return (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              {f.code({ path: 'name', label: 'Name', required: true, placeholder: 'team-skills', className: 'sm:col-span-2' })}
              {gitSourceFields(f, 'git', 'https://example.org/org/skills.git')}
            </div>
            <AdvancedPart id="skill-advanced" setCount={gitRareCount(f, 'git', ['path', 'names', 'depth', 'recurseSubmodules'])}>
              <div className="space-y-4">
                {f.list({ path: 'git.names', label: 'Selected Skills', hint: 'Directory names. Default: all skills.', placeholder: 'frontend-design', addLabel: 'Add Skill Directory' })}
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                  {gitCloneFields(f, 'git', 'Directory that contains the skills. Default: the complete repository.')}
                </div>
              </div>
            </AdvancedPart>
          </div>
        );
      }}
    />
  );
}
