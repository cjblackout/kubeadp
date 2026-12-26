import type { ProjectExternalSecretSpec } from '../api/client';
import { pruned, specFields } from '../forms/specFields';
import FormField from './FormField';
import ItemEditorTable from './ItemEditorTable';
import ListEditor from './ListEditor';

const NAME_RE = /^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$/;

type Mapping = NonNullable<ProjectExternalSecretSpec['data']>[number];

const cleanExternalSecret = (es: ProjectExternalSecretSpec): ProjectExternalSecretSpec => ({
  ...pruned(es),
  name: es.name.trim(),
  storeRef: { name: '', ...pruned(es.storeRef) },
});

interface ExternalSecretsEditorProps {
  items: ProjectExternalSecretSpec[];
  onChange: (items: ProjectExternalSecretSpec[]) => void;
  project: string;
}

/** Secrets the External Secrets Operator reads from a store such as OpenBao or Vault. */
export default function ExternalSecretsEditor({ items, onChange, project }: ExternalSecretsEditorProps) {
  return (
    <ItemEditorTable<ProjectExternalSecretSpec>
      items={items}
      onChange={(next) => onChange(next.map(cleanExternalSecret))}
      columns={[
        { key: 'name', header: 'Name', render: (e) => <span className="font-mono">{e.name}</span> },
        { key: 'store', header: 'Store', render: (e) => <span className="font-mono text-xs">{e.storeRef.name}</span> },
        { key: 'secret', header: 'Creates the Secret', render: (e) => <span className="font-mono text-xs">{project || 'project'}-{e.name}</span> },
      ]}
      addLabel="Add External Secret"
      itemLabel="external secret"
      createDraft={() => ({ name: '', storeRef: { name: '', kind: 'ClusterSecretStore' } })}
      validateDraft={(d, index, all) => [
        ...(d.name.trim() ? [] : ['Name is required.']),
        ...(d.name.trim() && !NAME_RE.test(d.name.trim()) ? ['Name: lowercase letters, digits and hyphens, at most 40.'] : []),
        ...(all.some((e, i) => i !== index && e.name === d.name.trim()) ? ['The name is already used.'] : []),
        ...(d.storeRef.name.trim() ? [] : ['Store is required.']),
        ...(d.data?.length || d.dataFrom?.length ? [] : ['Add an entry of the store: all its keys, or single keys.']),
      ]}
      renderEditor={(draft, setDraft) => {
        const f = specFields({ spec: draft, onChange: setDraft, idPrefix: 'external-' });
        return (
          <div className="space-y-4">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              {f.code({
                path: 'name',
                label: 'Name',
                required: true,
                hint: `Creates the Secret ${project || 'project'}-${draft.name || 'name'}. Use it under Credentials.`,
                placeholder: 'registry',
              })}
              {f.duration({ path: 'refreshInterval', label: 'Read Again Every', default: '1h' })}
              {f.code({ path: 'storeRef.name', label: 'Store', required: true, placeholder: 'openbao' })}
              {f.select({
                path: 'storeRef.kind',
                label: 'Store Is Available In',
                options: [
                  { value: 'ClusterSecretStore', label: 'The whole cluster (ClusterSecretStore)' },
                  { value: 'SecretStore', label: 'This namespace (SecretStore)' },
                ],
              })}
            </div>
            <FormField id="external-dataFrom" label="All Keys Of" hint="Entries of the store that are copied completely.">
              <ListEditor
                id="external-dataFrom"
                values={(draft.dataFrom ?? []).map((d) => d.key)}
                onChange={(keys) => setDraft({ ...draft, dataFrom: keys.map((key) => ({ key })) })}
                placeholder="team/registry"
                addLabel="Add Entry"
                mono
              />
            </FormField>
            <FormField id="external-data" label="Single Keys">
              <ItemEditorTable<Mapping>
                items={draft.data ?? []}
                onChange={(data) => setDraft({ ...draft, data })}
                columns={[
                  { key: 'secretKey', header: 'Key', render: (m) => <span className="font-mono">{m.secretKey}</span> },
                  { key: 'from', header: 'Read From', render: (m) => <span className="font-mono text-xs">{[m.key, m.property].filter(Boolean).join(' › ')}</span> },
                ]}
                addLabel="Add Key"
                itemLabel="key"
                createDraft={() => ({ secretKey: '', key: '' })}
                validateDraft={(m) => [
                  ...(m.secretKey.trim() ? [] : ['Key is required.']),
                  ...(m.key.trim() ? [] : ['Entry is required.']),
                ]}
                renderEditor={(mapping, setMapping) => {
                  const k = specFields({ spec: mapping, onChange: setMapping, idPrefix: 'external-key-' });
                  return (
                    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
                      {k.code({ path: 'secretKey', label: 'Key', required: true, hint: 'Its name in the Secret.', placeholder: 'token' })}
                      {k.code({ path: 'key', label: 'Entry', required: true, hint: 'Path in the store.', placeholder: 'team/registry' })}
                      {k.code({ path: 'property', label: 'Property', hint: 'Empty: the whole entry.', placeholder: 'password' })}
                      {k.code({ path: 'version', label: 'Version', hint: 'Empty: the newest.', placeholder: 'v1' })}
                    </div>
                  );
                }}
              />
            </FormField>
          </div>
        );
      }}
    />
  );
}
