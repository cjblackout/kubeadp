import type { CredentialSpec } from '../api/client';
import { list, text } from '../forms/spec';
import { monoInputClass } from '../lib/formStyles';
import FormField from './FormField';
import ItemEditorTable from './ItemEditorTable';
import ReferencePicker from './ReferencePicker';
import Select from './Select';

type Target = 'env' | 'file' | 'allEnv';

/** A credential while it is edited: the file mode is octal text, the target is explicit. */
export interface CredentialRow {
  name: string;
  secret: string;
  key: string;
  target: Target;
  env: string;
  mountPath: string;
  fileMode: string;
}

const TARGETS: { value: Target; label: string }[] = [
  { value: 'env', label: 'Environment variable' },
  { value: 'file', label: 'File' },
  { value: 'allEnv', label: 'All keys as environment variables' },
];

const emptyRow = (): CredentialRow => ({
  name: '', secret: '', key: '', target: 'env', env: '', mountPath: '', fileMode: '',
});

export const credentialRows = (credentials: CredentialSpec[] = []): CredentialRow[] =>
  credentials.map((c) => ({
    name: c.name,
    secret: c.secretRef.name,
    key: c.secretRef.key ?? '',
    target: c.mountPath ? 'file' : c.secretRef.key || c.env ? 'env' : 'allEnv',
    env: c.env ?? '',
    mountPath: c.mountPath ?? '',
    fileMode: c.fileMode != null ? c.fileMode.toString(8).padStart(4, '0') : '',
  }));

export const credentialSpecs = (rows: CredentialRow[]): CredentialSpec[] | undefined =>
  list(
    rows.map((r) => ({
      name: r.name.trim(),
      secretRef: { name: r.secret.trim(), key: r.target === 'allEnv' ? undefined : text(r.key) },
      env: r.target !== 'allEnv' && text(r.key) ? text(r.env) : undefined,
      mountPath: r.target === 'file' ? text(r.mountPath) : undefined,
      fileMode: r.target === 'file' && text(r.fileMode) ? parseInt(r.fileMode, 8) : undefined,
    })),
  );

function problems(row: CredentialRow, index: number | null, rows: CredentialRow[]): string[] {
  const out: string[] = [];
  if (!row.name.trim()) out.push('Name is required.');
  else if (rows.some((r, i) => i !== index && r.name === row.name.trim())) out.push('This name is already used.');
  if (!row.secret.trim()) out.push('Secret is required.');
  if (row.target === 'env' && !row.key.trim()) out.push('An environment variable needs a key of the Secret.');
  if (row.target === 'env' && !row.env.trim()) out.push('Variable is required.');
  if (row.target === 'file' && !row.mountPath.trim()) out.push('Path is required.');
  if (row.fileMode.trim() && !/^[0-7]{3,4}$/.test(row.fileMode.trim())) out.push('File mode is octal, for example 0440.');
  return out;
}

interface CredentialsEditorProps {
  items: CredentialRow[];
  onChange: (items: CredentialRow[]) => void;
  namespace: string;
}

/** Secrets given to an agent, a job or a session as a variable or a file. */
export default function CredentialsEditor({ items, onChange, namespace }: CredentialsEditorProps) {
  return (
    <ItemEditorTable<CredentialRow>
      items={items}
      onChange={onChange}
      columns={[
        { key: 'name', header: 'Name', render: (c) => <span className="font-mono">{c.name}</span> },
        {
          key: 'secret',
          header: 'Secret',
          render: (c) => <span className="font-mono">{c.key ? `${c.secret}/${c.key}` : c.secret}</span>,
        },
        {
          key: 'target',
          header: 'Available As',
          render: (c) => (
            <span className={c.target === 'allEnv' ? '' : 'font-mono'}>
              {c.target === 'file' ? c.mountPath : c.target === 'env' ? `$${c.env}` : 'Variables of all keys'}
            </span>
          ),
        },
      ]}
      createDraft={emptyRow}
      validateDraft={problems}
      addLabel="Add Credential"
      itemLabel="credential"
      renderEditor={(draft, setDraft) => {
        const input = (key: 'name' | 'key' | 'env' | 'mountPath' | 'fileMode', placeholder: string) => (
          <input
            id={`credential-${key}`}
            type="text"
            value={draft[key]}
            onChange={(e) => setDraft({ ...draft, [key]: e.target.value })}
            placeholder={placeholder}
            className={monoInputClass}
          />
        );
        return (
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <FormField id="credential-name" label="Name" required>
              {input('name', 'github-token')}
            </FormField>
            <FormField id="credential-secret" label="Secret" required>
              <ReferencePicker
                id="credential-secret"
                kind="secret"
                namespace={namespace}
                value={draft.secret}
                onChange={(secret) => setDraft({ ...draft, secret })}
                allowCustom
              />
            </FormField>
            <FormField id="credential-target" label="Available As">
              <Select
                id="credential-target"
                value={draft.target}
                onChange={(target) => setDraft({ ...draft, target: target as Target })}
                options={TARGETS}
              />
            </FormField>
            {draft.target !== 'allEnv' && (
              <FormField
                id="credential-key"
                label="Key"
                required={draft.target === 'env'}
                hint={draft.target === 'file' ? 'Empty: a directory with one file per key.' : undefined}
              >
                {input('key', 'token')}
              </FormField>
            )}
            {(draft.target === 'env' || (draft.target === 'file' && draft.key.trim())) && (
              <FormField
                id="credential-env"
                label="Variable"
                required={draft.target === 'env'}
                hint={draft.target === 'file' ? 'Also as an environment variable. Optional.' : undefined}
              >
                {input('env', 'GITHUB_TOKEN')}
              </FormField>
            )}
            {draft.target === 'file' && (
              <>
                <FormField id="credential-mountPath" label="Path" required>
                  {input('mountPath', '/home/agent/.ssh/id_ed25519')}
                </FormField>
                <FormField id="credential-fileMode" label="File Mode" hint="Octal. Default: 0600.">
                  {input('fileMode', '0600')}
                </FormField>
              </>
            )}
          </div>
        );
      }}
    />
  );
}
