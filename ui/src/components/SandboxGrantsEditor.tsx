import React from 'react';
import { RunGrantsInput } from '../api/client';
import ListEditor from './ListEditor';

const ENV_NAME_RE = /^[A-Za-z_][A-Za-z0-9_]*\*?$/;

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 mb-1.5';

export interface SandboxGrantsEditorProps {
  value: RunGrantsInput;
  onChange: (value: RunGrantsInput) => void;
  idPrefix?: string;
}

/** Read-only paths, read-write paths, and allowed environment variables for a sandbox. */
export default function SandboxGrantsEditor({
  value,
  onChange,
  idPrefix = 'grants',
}: SandboxGrantsEditorProps) {
  const roPaths = value.roPaths ?? [];
  const rwPaths = value.rwPaths ?? [];
  const env = value.env ?? [];

  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        <div>
          <label className={labelClass}>Read-Only Paths</label>
          <ListEditor
            id={`${idPrefix}-ro`}
            values={roPaths}
            onChange={(next) => onChange({ ...value, roPaths: next })}
            placeholder="/opt/tools"
            addLabel="Add Path"
            mono
          />
        </div>
        <div>
          <label className={labelClass}>Read-Write Paths</label>
          <ListEditor
            id={`${idPrefix}-rw`}
            values={rwPaths}
            onChange={(next) => onChange({ ...value, rwPaths: next })}
            placeholder="/workspace/cache"
            addLabel="Add Path"
            mono
          />
        </div>
      </div>
      <div>
        <label className={labelClass}>Allowed Environment Variables</label>
        <ListEditor
          id={`${idPrefix}-env`}
          values={env}
          onChange={(next) => onChange({ ...value, env: next })}
          placeholder="MY_VAR (a trailing * matches a prefix)"
          addLabel="Add Variable"
          mono
          validate={(v) =>
            !ENV_NAME_RE.test(v) || v.length > 128
              ? 'Must be an environment variable name, optionally ending in *'
              : null
          }
        />
      </div>
    </div>
  );
}
