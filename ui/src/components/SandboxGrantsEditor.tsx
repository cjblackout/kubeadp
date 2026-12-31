import type { RunGrantsInput } from '../api/client';
import FormField from './FormField';
import ListEditor from './ListEditor';

const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]{0,126}\*?$/;

interface SandboxGrantsEditorProps {
  value: RunGrantsInput;
  onChange: (value: RunGrantsInput) => void;
  idPrefix?: string;
}

const path = (v: string) => (v.startsWith('/') ? null : 'An absolute path is required.');

/** What a sandbox sees of the agent pod besides the worktree. */
export default function SandboxGrantsEditor({ value, onChange, idPrefix = 'grants' }: SandboxGrantsEditorProps) {
  return (
    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
      <FormField id={`${idPrefix}-ro`} label="Read-Only Paths" hint="Files and directories of the agent pod.">
        <ListEditor
          id={`${idPrefix}-ro`}
          values={value.roPaths ?? []}
          onChange={(roPaths) => onChange({ ...value, roPaths })}
          placeholder="/opt/tools"
          addLabel="Add Read-Only Path"
          validate={path}
          mono
        />
      </FormField>
      <FormField id={`${idPrefix}-rw`} label="Read-Write Paths" hint="Shared with all other runs on the agent.">
        <ListEditor
          id={`${idPrefix}-rw`}
          values={value.rwPaths ?? []}
          onChange={(rwPaths) => onChange({ ...value, rwPaths })}
          placeholder="/workspace/cache"
          addLabel="Add Read-Write Path"
          validate={path}
          mono
        />
      </FormField>
      <FormField id={`${idPrefix}-env`} label="Inherited Environment Variables" hint="Variable names of the agent. A trailing * matches any suffix.">
        <ListEditor
          id={`${idPrefix}-env`}
          values={value.env ?? []}
          onChange={(env) => onChange({ ...value, env })}
          placeholder="GOPROXY"
          addLabel="Add Variable"
          validate={(v) => (ENV_NAME_RE.test(v) ? null : 'Letters, digits and underscores, with an optional trailing *.')}
          mono
        />
      </FormField>
    </div>
  );
}
