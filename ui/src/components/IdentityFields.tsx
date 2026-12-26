import { inputClass, invalidClass, monoInputClass } from '../lib/formStyles';
import FormField from './FormField';
import { nameError } from './NameField';
import NamespaceField from './NamespaceField';

interface IdentityFieldsProps {
  isEdit: boolean;
  name: string;
  onNameChange: (name: string) => void;
  nameError?: string;
  namePlaceholder: string;
  namespace: string;
  onNamespaceChange: (namespace: string) => void;
  namespaceHint?: string;
  displayName: string;
  onDisplayNameChange: (value: string) => void;
  displayNamePlaceholder: string;
  displayNameId: string;
  description: string;
  onDescriptionChange: (value: string) => void;
  descriptionId: string;
}

/** What a person types, as an object name: "Web App" becomes "web-app". */
const asName = (value: string) =>
  value
    .normalize('NFKD')
    .toLowerCase()
    .replace(/[\u0300-\u036f]/g, '')
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63);

/** Name, namespace and description of a project or team. */
export default function IdentityFields(props: IdentityFieldsProps) {
  const { isEdit, name, namespace, displayName } = props;
  // A wrong character shows at once, a missing name only after the first try to save.
  const problem = props.nameError ?? (isEdit ? undefined : nameError(name));
  return (
    <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
      <FormField id={props.displayNameId} label="Display Name" hint="Shown everywhere in the console." className="sm:col-span-2">
        <input
          id={props.displayNameId}
          type="text"
          value={displayName}
          onChange={(e) => {
            // The name follows until it is changed by hand.
            if (!isEdit && name === asName(displayName)) props.onNameChange(asName(e.target.value));
            props.onDisplayNameChange(e.target.value);
          }}
          placeholder={props.displayNamePlaceholder}
          className={inputClass}
        />
      </FormField>
      <FormField
        id="name"
        label="Name"
        required={!isEdit}
        error={problem}
        hint={isEdit ? 'Fixed after creation.' : 'Lowercase letters, digits and hyphens. Cannot be changed later.'}
      >
        <input
          id="name"
          type="text"
          value={name}
          disabled={isEdit}
          onChange={(e) => props.onNameChange(e.target.value.toLowerCase().replace(/\s+/g, '-'))}
          placeholder={props.namePlaceholder}
          className={problem ? `${monoInputClass} ${invalidClass}` : monoInputClass}
        />
      </FormField>
      <NamespaceField id="namespace" value={namespace} onChange={props.onNamespaceChange} isEdit={isEdit} hint={props.namespaceHint} />
      <FormField id={props.descriptionId} label="Description" className="sm:col-span-2">
        <textarea
          id={props.descriptionId}
          rows={2}
          value={props.description}
          placeholder="What it is for"
          onChange={(e) => props.onDescriptionChange(e.target.value)}
          className={inputClass}
        />
      </FormField>
    </div>
  );
}
