import type { RunGrantsInput } from '../api/client';
import FormField from './FormField';
import ListEditor from './ListEditor';

const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]{0,126}\*?$/;

interface SandboxGrantsEditorProps {
  value: RunGrantsInput;
  onChange: (value: RunGrantsInput) => void;
  idPrefix?: string;
}

const path = (v: string) => (v.startsWith('/') ? null : 'Must be an absolute path starting with /.');

/** What a sandbox sees of the agent pod besides the worktree. */
export default function SandboxGrantsEditor({ value, onChange, idPrefix = 'grants' }: SandboxGrantsEditorProps) {
  return (
    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
      <FormField id={`${idPrefix}-ro`} label="Paths to Read" hint="Folders and files of the agent pod.">
        <ListEditor
          id={`${idPrefix}-ro`}
          values={value.roPaths ?? []}
          onChange={(roPaths) => onChange({ ...value, roPaths })}
          placeholder="/opt/tools"
          addLabel="Add Path to Read"
          validate={path}
          mono
        />
      </FormField>
      <FormField id={`${idPrefix}-rw`} label="Paths to Write" hint="Shared with everything else on the agent.">
        <ListEditor
          id={`${idPrefix}-rw`}
          values={value.rwPaths ?? []}
          onChange={(rwPaths) => onChange({ ...value, rwPaths })}
          placeholder="/workspace/cache"
          addLabel="Add Path to Write"
          validate={path}
          mono
        />
      </FormField>
      <FormField id={`${idPrefix}-env`} label="Variables of the Agent" hint="Names. A * at the end stands for any ending.">
        <ListEditor
          id={`${idPrefix}-env`}
          values={value.env ?? []}
          onChange={(env) => onChange({ ...value, env })}
          placeholder="GOPROXY"
          addLabel="Add Variable"
          validate={(v) => (ENV_NAME_RE.test(v) ? null : 'Letters, digits and _, with a * only at the end.')}
          mono
        />
      </FormField>
    </div>
  );
}
