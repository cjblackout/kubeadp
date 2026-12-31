import type { CredentialSpec, ProjectExternalSecretSpec } from '../api/client';
import { list, text } from '../forms/spec';
import { monoInputClass } from '../lib/formStyles';
import ExternalSecretFields, { cleanExternalSecret, emptyExternalSecret, externalSecretProblems } from './ExternalSecretFields';
import FileModeSelect, { FILE_MODE_RE, fileModeNumber, fileModeText } from './FileModeSelect';
import FormField from './FormField';
import ItemEditorTable from './ItemEditorTable';
import KeyPicker from './KeyPicker';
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
    fileMode: fileModeText(c.fileMode),
  }));

export const credentialSpecs = (rows: CredentialRow[]): CredentialSpec[] | undefined =>
  list(
    rows.map((r) => ({
      name: r.name.trim(),
      secretRef: { name: r.secret.trim(), key: r.target === 'allEnv' ? undefined : text(r.key) },
      env: r.target !== 'allEnv' && text(r.key) ? text(r.env) : undefined,
      mountPath: r.target === 'file' ? text(r.mountPath) : undefined,
      fileMode: r.target === 'file' && text(r.fileMode) ? fileModeNumber(r.fileMode) : undefined,
    })),
  );

function problems(row: CredentialRow, index: number | null, rows: CredentialRow[]): string[] {
  const out: string[] = [];
  if (!row.name.trim()) out.push('Name is required.');
  else if (rows.some((r, i) => i !== index && r.name === row.name.trim())) out.push('This name is already used.');
  if (!row.secret.trim()) out.push('Secret is required.');
  if (row.target === 'env' && !row.key.trim()) out.push('Key is required.');
  if (row.target === 'env' && !row.env.trim()) out.push('Variable is required.');
  if (row.target === 'file' && !row.mountPath.trim()) out.push('Path is required.');
  if (row.fileMode.trim() && !FILE_MODE_RE.test(row.fileMode.trim())) out.push('The file mode must be octal, for example 0440.');
  return out;
}

interface CredentialsEditorProps {
  items: CredentialRow[];
  onChange: (items: CredentialRow[]) => void;
  namespace: string;
  /** The secrets a project reads from an external store, shown in the same list. */
  external?: { items: ProjectExternalSecretSpec[]; onChange: (items: ProjectExternalSecretSpec[]) => void; project: string };
}

/** A row of the list: a Secret of the cluster, or one that is created from an external store. */
type Entry = CredentialRow & { external?: ProjectExternalSecretSpec };

/** Secrets given to an agent, a job or a session as a variable or a file. */
export default function CredentialsEditor({ items, onChange, namespace, external }: CredentialsEditorProps) {
  const entries: Entry[] = [...(external?.items ?? []).map((item) => ({ ...emptyRow(), name: item.name, external: item })), ...items];
  const createdSecret = (name: string) => `${external?.project || 'project'}-${name || 'name'}`;
  return (
    <ItemEditorTable<Entry>
      items={entries}
      onChange={(next) => {
        external?.onChange(next.flatMap((entry) => (entry.external ? [cleanExternalSecret(entry.external)] : [])));
        onChange(next.filter((entry) => !entry.external).map(({ external: _none, ...row }) => row));
      }}
      columns={[
        { key: 'name', header: 'Name', render: (c) => <span className="font-mono">{c.name}</span> },
        ...(external ? [{ key: 'type', header: 'Type', render: (c: Entry) => (c.external ? 'External Secret' : 'Secret') }] : []),
        {
          key: 'secret',
          header: external ? 'Source' : 'Secret',
          render: (c) => (
            <span className="font-mono">{c.external ? c.external.storeRef.name : c.key ? `${c.secret}/${c.key}` : c.secret}</span>
          ),
        },
        {
          key: 'target',
          header: 'Available As',
          render: (c) => (
            <span className={c.target === 'allEnv' ? '' : 'font-mono'}>
              {c.external ? `Secret ${createdSecret(c.name)}` : c.target === 'file' ? c.mountPath : c.target === 'env' ? `$${c.env}` : 'Variables of all keys'}
            </span>
          ),
        },
      ]}
      createDraft={emptyRow}
      validateDraft={(draft, index, all) =>
        draft.external
          ? externalSecretProblems(draft.external, all.flatMap((entry, i) => (i !== index && entry.external ? [entry.external.name] : [])))
          : // The two types have names of their own; the position is the one in the complete list.
            problems(draft, index, all.map((entry) => (entry.external ? { ...entry, name: '' } : entry)))
      }
      addLabel="Add Credential"
      itemLabel="credential"
      renderEditor={(draft, setDraft) => {
        const input = (key: 'name' | 'env' | 'mountPath', placeholder: string) => (
          <input
            id={`credential-${key}`}
            type="text"
            value={draft[key]}
            onChange={(e) => setDraft({ ...draft, [key]: e.target.value })}
            placeholder={placeholder}
            className={monoInputClass}
          />
        );
        const type = external && (
          <FormField
            id="credential-type"
            label="Type"
            hint={draft.external ? 'Creates a Secret from OpenBao, Vault or another store.' : 'Provides a Secret to jobs and sessions.'}
          >
            <Select
              id="credential-type"
              value={draft.external ? 'external' : 'secret'}
              onChange={(next) => setDraft(next === 'external' ? { ...emptyRow(), external: emptyExternalSecret() } : emptyRow())}
              options={[
                { value: 'secret', label: 'Secret' },
                { value: 'external', label: 'External Secret' },
              ]}
            />
          </FormField>
        );
        if (draft.external) {
          return (
            <ExternalSecretFields
              type={type}
              value={draft.external}
              onChange={(next) => setDraft({ ...draft, name: next.name, external: next })}
              namespace={namespace}
              secretName={createdSecret(draft.external.name)}
            />
          );
        }
        return (
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            {type}
            <FormField id="credential-name" label="Name" required>
              {input('name', 'github-token')}
            </FormField>
            <FormField id="credential-secret" label="Secret" required>
              <ReferencePicker
                id="credential-secret"
                kind="secret"
                namespace={namespace}
                value={draft.secret}
                onChange={(secret) => setDraft({ ...draft, secret, key: '' })}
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
                hint={draft.target === 'file' && !draft.key ? 'Creates a directory with one file per key.' : undefined}
              >
                <KeyPicker
                  id="credential-key"
                  kind="secret"
                  namespace={namespace}
                  name={draft.secret}
                  value={draft.key}
                  onChange={(key) => setDraft({ ...draft, key })}
                  emptyLabel={draft.target === 'file' ? 'All Keys' : undefined}
                  example="token"
                />
              </FormField>
            )}
            {(draft.target === 'env' || (draft.target === 'file' && draft.key.trim())) && (
              <FormField
                id="credential-env"
                label="Variable"
                required={draft.target === 'env'}
                hint={draft.target === 'file' ? 'Additional environment variable. Optional.' : undefined}
              >
                {input('env', 'GITHUB_TOKEN')}
              </FormField>
            )}
            {draft.target === 'file' && (
              <>
                <FormField id="credential-mountPath" label="Path" required>
                  {input('mountPath', '/home/agent/.ssh/id_ed25519')}
                </FormField>
                <FormField id="credential-fileMode" label="File Mode">
                  <FileModeSelect id="credential-fileMode" value={draft.fileMode} onChange={(fileMode) => setDraft({ ...draft, fileMode })} defaultMode="0600" />
                </FormField>
              </>
            )}
          </div>
        );
      }}
    />
  );
}
