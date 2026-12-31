import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api, type ProjectExternalSecretSpec } from '../api/client';
import { pruned, specFields } from '../forms/specFields';
import FormField from './FormField';
import ItemEditorTable from './ItemEditorTable';
import Select from './Select';
import ListEditor from './ListEditor';

const NAME_RE = /^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$/;

type Mapping = NonNullable<ProjectExternalSecretSpec['data']>[number];

export const cleanExternalSecret = (es: ProjectExternalSecretSpec): ProjectExternalSecretSpec => ({
  ...pruned(es),
  name: es.name.trim(),
  storeRef: { name: '', ...pruned(es.storeRef) },
});

export const emptyExternalSecret = (): ProjectExternalSecretSpec => ({ name: '', storeRef: { name: '', kind: 'ClusterSecretStore' } });

export function externalSecretProblems(d: ProjectExternalSecretSpec, otherNames: string[]): string[] {
  const name = d.name.trim();
  return [
    ...(name ? [] : ['Name is required.']),
    ...(name && !NAME_RE.test(name) ? ['Lowercase letters, digits and hyphens, maximum 40 characters.'] : []),
    ...(otherNames.includes(name) ? ['The name is already in use.'] : []),
    ...(d.storeRef.name.trim() ? [] : ['Store is required.']),
    ...(d.data?.length || d.dataFrom?.length ? [] : ['Add at least one store entry or individual key.']),
  ];
}

const OTHER = 'other';

/** The stores of the cluster and of the namespace; "Other" takes the name of a store that cannot be listed. */
function StoreFields({ value, onChange, namespace }: {
  value: ProjectExternalSecretSpec['storeRef'];
  onChange: (next: ProjectExternalSecretSpec['storeRef']) => void;
  namespace: string;
}) {
  const [other, setOther] = useState(false);
  const { data, isLoading } = useQuery({
    queryKey: ['secret-stores', namespace],
    queryFn: async () => {
      const names = (kind: 'clustersecretstores' | 'secretstores') =>
        api.listReferences(namespace, kind).then((r) => r.items ?? [], () => []);
      const [cluster, own] = await Promise.all([names('clustersecretstores'), names('secretstores')]);
      return [
        ...cluster.map((name) => ({ value: `ClusterSecretStore/${name}`, label: name, group: 'Cluster-Wide' })),
        ...own.map((name) => ({ value: `SecretStore/${name}`, label: name, group: `Namespace ${namespace}` })),
      ];
    },
    enabled: Boolean(namespace),
  });
  const stores = data ?? [];
  const chosen = value.name ? `${value.kind || 'SecretStore'}/${value.name}` : '';
  const typing = other || (!isLoading && chosen !== '' && !stores.some((s) => s.value === chosen));
  const f = specFields({ spec: value, onChange, idPrefix: 'external-store-' });
  return (
    <>
      <FormField id="external-store" label="Store" required hint={!isLoading && stores.length === 0 ? 'No stores found. Select Other to enter a name.' : undefined}>
        <Select
          id="external-store"
          value={typing ? OTHER : chosen}
          onChange={(next) => {
            setOther(next === OTHER);
            const [kind, name] = next === OTHER ? ['', ''] : next.split('/');
            onChange({ kind: kind === 'SecretStore' ? kind : 'ClusterSecretStore', name });
          }}
          options={[...stores, { value: OTHER, label: 'Other', group: 'Not Listed' }]}
          placeholder={isLoading ? 'Loading stores' : 'Select a store'}
        />
      </FormField>
      {typing && (
        <>
          {f.code({ path: 'name', label: 'Store Name', required: true, placeholder: 'openbao' })}
          {f.select({
            path: 'kind',
            label: 'Store Scope',
            options: [
              { value: 'ClusterSecretStore', label: 'Cluster-Wide' },
              { value: 'SecretStore', label: `Namespace ${namespace}` },
            ],
          })}
        </>
      )}
    </>
  );
}

interface ExternalSecretFieldsProps {
  /** The type of the credential, as the first field. */
  type: React.ReactNode;
  value: ProjectExternalSecretSpec;
  onChange: (next: ProjectExternalSecretSpec) => void;
  namespace: string;
  /** Name of the Secret that is created. */
  secretName: string;
}

/** A Secret that the External Secrets Operator reads from a store such as OpenBao or Vault. */
export default function ExternalSecretFields({ type, value: draft, onChange: setDraft, namespace, secretName }: ExternalSecretFieldsProps) {
  const f = specFields({ spec: draft, onChange: setDraft, idPrefix: 'external-' });
  return (
    <div className="space-y-4">
      <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
        {type}
        {f.code({ path: 'name', label: 'Name', required: true, hint: `Creates the Secret ${secretName}.`, placeholder: 'registry' })}
        <StoreFields value={draft.storeRef} onChange={(storeRef) => setDraft({ ...draft, storeRef })} namespace={namespace} />
        {f.duration({ path: 'refreshInterval', label: 'Refresh Interval', default: '1h' })}
      </div>
      <FormField id="external-dataFrom" label="Complete Entries" hint="Store entries of which all keys are imported.">
        <ListEditor
          id="external-dataFrom"
          values={(draft.dataFrom ?? []).map((d) => d.key)}
          onChange={(keys) => setDraft({ ...draft, dataFrom: keys.map((key) => ({ key })) })}
          placeholder="team/registry"
          addLabel="Add Entry"
          mono
        />
      </FormField>
      <FormField id="external-data" label="Individual Keys">
        <ItemEditorTable<Mapping>
          items={draft.data ?? []}
          onChange={(data) => setDraft({ ...draft, data })}
          columns={[
            { key: 'secretKey', header: 'Key', render: (m) => <span className="font-mono">{m.secretKey}</span> },
            { key: 'from', header: 'Source', render: (m) => <span className="font-mono text-xs">{[m.key, m.property].filter(Boolean).join(' › ')}</span> },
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
                {k.code({ path: 'secretKey', label: 'Key', required: true, hint: 'Key in the Secret.', placeholder: 'token' })}
                {k.code({ path: 'key', label: 'Entry', required: true, hint: 'Path of the store entry.', placeholder: 'team/registry' })}
                {k.code({ path: 'property', label: 'Property', hint: 'Default: the complete entry.', placeholder: 'password' })}
                {k.code({ path: 'version', label: 'Version', hint: 'Default: the latest version.', placeholder: 'v1' })}
              </div>
            );
          }}
        />
      </FormField>
    </div>
  );
}
