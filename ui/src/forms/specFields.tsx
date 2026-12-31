import type { ReactNode } from 'react';
import Checkbox from '../components/Checkbox';
import DurationInput, { durationSeconds, type DurationBase } from '../components/DurationInput';
import EffortSelect from '../components/EffortSelect';
import FormField from '../components/FormField';
import ListEditor from '../components/ListEditor';
import ReferencePicker, { type ReferenceKind } from '../components/ReferencePicker';
import KeyPicker from '../components/KeyPicker';
import SecretOrValueField from '../components/SecretOrValueField';
import Select, { type SelectOption } from '../components/Select';
import TriSelect, { boolToTri, triToBool } from '../components/TriSelect';
import { inputClass, invalidClass, monoInputClass } from '../lib/formStyles';

type Spec = Record<string, unknown>;

const isObject = (value: unknown): value is Spec =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

export function getPath(spec: unknown, path: string): unknown {
  return path.split('.').reduce<unknown>((at, key) => (isObject(at) ? at[key] : undefined), spec);
}

export function setPath<T extends object>(spec: T, path: string, value: unknown): T {
  const [key, ...rest] = path.split('.');
  const at = (spec as Spec)[key];
  return { ...spec, [key]: rest.length > 0 ? setPath(isObject(at) ? at : {}, rest.join('.'), value) : value };
}

/** Drops empty texts, lists and objects at every level; what is left is what the user set. */
export function pruned<T>(value: T): T | undefined {
  if (value === null || value === undefined) return undefined;
  if (typeof value === 'string') return (value.trim() || undefined) as T | undefined;
  if (Array.isArray(value)) {
    const items = value.map(pruned).filter((v) => v !== undefined);
    return (items.length > 0 ? items : undefined) as T | undefined;
  }
  if (!isObject(value)) return value;
  const entries = Object.entries(value)
    .map(([key, v]) => [key, pruned(v)] as const)
    .filter(([, v]) => v !== undefined);
  return (entries.length > 0 ? Object.fromEntries(entries) : undefined) as T | undefined;
}

/** Number of values set below a value. */
export function countLeaves(value: unknown): number {
  const v = pruned(value);
  if (v === undefined) return 0;
  return isObject(v) ? Object.values(v).reduce<number>((sum, x) => sum + countLeaves(x), 0) : 1;
}

/** A field without a name selects nothing: a reference counts only with one. */
export const namedRef = <T extends { name?: string }>(ref: T | undefined): T | undefined =>
  ref?.name?.trim() ? (pruned(ref) as T) : undefined;

interface FieldOptions {
  /** Place of the value in the spec, for example "worker.a2a.ackSecs". */
  path: string;
  label: string;
  hint?: ReactNode;
  required?: boolean;
  error?: string;
  className?: string;
}

interface SpecFieldsOptions<T extends object> {
  spec: T;
  onChange: (next: T) => void;
  /** What applies to an empty field, for example the spec of the template. */
  inherited?: object;
  /** Where the inherited values come from: "From the template." */
  inheritedFrom?: string;
  namespace?: string;
  disabled?: boolean;
  /** Keeps the element ids apart when the same paths are edited twice on a page. */
  idPrefix?: string;
}

/**
 * The controls of a form that edits a spec in place. Every control names the
 * path of its value; its element id is the path with hyphens. An empty control
 * shows the inherited value, else the default, as its placeholder.
 */
export function specFields<T extends object>({
  spec,
  onChange,
  inherited,
  inheritedFrom = 'From the template.',
  namespace,
  disabled,
  idPrefix = '',
}: SpecFieldsOptions<T>) {
  const get = (path: string) => getPath(spec, path);
  const set = (path: string, value: unknown) => onChange(setPath(spec, path, value));
  const idOf = (path: string) => idPrefix + path.replace(/\./g, '-');
  const str = (value: unknown) => (value === undefined || value === null ? '' : String(value));

  const field = (o: FieldOptions, control: (id: string, above: unknown) => ReactNode) => {
    const above = inherited ? getPath(inherited, o.path) : undefined;
    const own = get(o.path);
    const takesAbove = above !== undefined && above !== '' && (own === undefined || own === '');
    const hint = takesAbove ? [o.hint, inheritedFrom].filter(Boolean).join(' ') : o.hint;
    return (
      <FormField
        key={o.path}
        id={idOf(o.path)}
        label={o.label}
        required={o.required}
        error={o.error}
        hint={typeof o.hint === 'object' ? o.hint : hint}
        className={o.className}
      >
        {control(idOf(o.path), above)}
      </FormField>
    );
  };

  const input = (o: FieldOptions & { placeholder?: string | number }, type: 'text' | 'number', mono: boolean, limits = {}) =>
    field(o, (id, above) => {
      const base = mono ? monoInputClass : inputClass;
      return (
        <input
          id={id}
          type={type}
          value={str(get(o.path))}
          disabled={disabled}
          onChange={(e) => {
            const v = e.target.value;
            set(o.path, type === 'number' ? (v === '' ? undefined : Number(v)) : v);
          }}
          placeholder={str(above ?? o.placeholder)}
          className={o.error ? `${base} ${invalidClass}` : base}
          {...limits}
        />
      );
    });

  const fields = {
    get,
    set,
    /** How many values are set below these paths. */
    count: (...paths: string[]) => paths.reduce((sum, path) => sum + countLeaves(get(path)), 0),

    text: (o: FieldOptions & { placeholder?: string }) => input(o, 'text', false),
    code: (o: FieldOptions & { placeholder?: string }) => input(o, 'text', true),
    number: (o: FieldOptions & { placeholder?: number | string; min?: number; max?: number }) =>
      input(o, 'number', false, { min: o.min, max: o.max }),

    area: (o: FieldOptions & { placeholder?: string; rows?: number }) =>
      field(o, (id, above) => (
        <textarea
          id={id}
          rows={o.rows ?? 3}
          value={str(get(o.path))}
          onChange={(e) => set(o.path, e.target.value)}
          placeholder={str(above ?? o.placeholder)}
          className={inputClass}
        />
      )),

    duration: (o: FieldOptions & { default?: string | number; base?: DurationBase; defaultUnit?: 's' | 'm' | 'h' }) =>
      field(o, (id, above) => {
        const base = o.base ?? 'duration';
        return (
          <DurationInput
            id={id}
            label={o.label}
            base={base}
            value={str(get(o.path))}
            onChange={(v) => set(o.path, v === '' ? undefined : base === 'duration' ? v : Number(v))}
            defaultValue={str(above ?? o.default)}
            defaultUnit={o.defaultUnit}
            invalid={!!o.error}
          />
        );
      }),

    onOff: (o: FieldOptions & { default?: string }) => {
      const above = inherited ? getPath(inherited, o.path) : undefined;
      return (
        <TriSelect
          key={o.path}
          id={idOf(o.path)}
          label={o.label}
          hint={typeof o.hint === 'string' ? o.hint : undefined}
          value={boolToTri(get(o.path) as boolean | undefined)}
          onChange={(v) => set(o.path, triToBool(v))}
          effectiveDefault={typeof above === 'boolean' ? `${above ? 'On' : 'Off'}, from the template` : o.default}
        />
      );
    },

    /** A choice that is either on or not set. */
    check: (o: FieldOptions) => (
      <Checkbox
        key={o.path}
        id={idOf(o.path)}
        checked={Boolean(get(o.path))}
        onChange={(on) => set(o.path, on || undefined)}
        label={o.label}
        hint={o.hint}
      />
    ),

    select: (o: FieldOptions & { options: SelectOption[]; placeholder?: string }) =>
      field(o, (id) => (
        <Select
          id={id}
          value={str(get(o.path))}
          onChange={(v) => set(o.path, v || undefined)}
          options={o.options}
          placeholder={o.placeholder}
          disabled={disabled}
        />
      )),

    effort: (o: FieldOptions) =>
      field(o, (id) => <EffortSelect id={id} value={str(get(o.path))} onChange={(v) => set(o.path, v || undefined)} />),

    list: (o: FieldOptions & { placeholder?: string; addLabel?: string }) =>
      field(o, (id) => (
        <ListEditor
          id={id}
          values={(get(o.path) as string[] | undefined) ?? []}
          onChange={(v) => set(o.path, v)}
          placeholder={o.placeholder}
          addLabel={o.addLabel}
          mono
        />
      )),

    secretOrValue: (o: FieldOptions & { placeholder?: string }) => (
      <SecretOrValueField
        key={o.path}
        id={idOf(o.path)}
        label={o.label}
        value={get(o.path) as never}
        onChange={(v) => set(o.path, v)}
        valuePlaceholder={o.placeholder}
        namespace={namespace}
      />
    ),

    /** A ConfigMap, Secret or other object of the namespace, by name. */
    reference: (o: FieldOptions & { kind: ReferenceKind }) =>
      field(o, (id) => (
        <ReferencePicker
          id={id}
          kind={o.kind}
          namespace={namespace}
          value={str(get(o.path))}
          onChange={(v) => set(o.path, v)}
          includeEmpty={!o.required}
          allowCustom
        />
      )),

    /** The key of the ConfigMap or Secret reference at `path`. */
    key: (o: { path: string; kind: 'configmap' | 'secret'; hint?: string; emptyLabel?: string; example?: string }) =>
      field({ path: `${o.path}.key`, label: 'Key', hint: o.hint }, (id) => (
        <KeyPicker
          id={id}
          kind={o.kind}
          namespace={namespace}
          name={str(get(`${o.path}.name`))}
          value={str(get(`${o.path}.key`))}
          onChange={(v) => set(`${o.path}.key`, v)}
          emptyLabel={o.emptyLabel}
          example={o.example}
        />
      )),

    /** One key of a ConfigMap or Secret at `path`, with its source when both are possible. */
    keyRef: (o: { path: string; label: string; hint?: string; keyPlaceholder?: string; optionalLabel?: string } & ({ kind: 'configmap' | 'secret' } | { kind: 'either' })) => {
      const at = (get(o.path) ?? {}) as Spec;
      const source = o.kind !== 'either' ? '' : at.secretRef ? '.secretRef' : '.configMapRef';
      const kind = o.kind !== 'either' ? o.kind : at.secretRef ? 'secret' : 'configmap';
      const named = Boolean(getPath(at, source ? `${source.slice(1)}.name` : 'name'));
      return (
        <div key={o.path} className="space-y-3">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            {o.kind === 'either' && (
              <FormField id={`${idOf(o.path)}-source`} label={o.label}>
                <Select
                  id={`${idOf(o.path)}-source`}
                  value={kind}
                  onChange={(v) => set(o.path, v === 'secret' ? { secretRef: {} } : { configMapRef: {} })}
                  options={[
                    { value: 'configmap', label: 'From a ConfigMap' },
                    { value: 'secret', label: 'From a Secret' },
                  ]}
                />
              </FormField>
            )}
            {fields.reference({
              path: `${o.path}${source}.name`,
              label: o.kind === 'either' ? (kind === 'secret' ? 'Secret' : 'ConfigMap') : o.label,
              hint: o.hint,
              kind,
            })}
            {named && fields.key({ path: `${o.path}${source}`, kind, example: o.keyPlaceholder })}
          </div>
          {named && o.optionalLabel && fields.check({ path: `${o.path}${source}.optional`, label: o.optionalLabel })}
        </div>
      );
    },

    /** Seconds of a duration in the spec or in the inherited one, for comparisons. */
    seconds: (path: string) => durationSeconds(str(get(path))),
  };
  return fields;
}

export type SpecFields = ReturnType<typeof specFields>;

export type FieldDef =
  | { control: 'text'; path: string; label: string; hint?: ReactNode; required?: boolean; placeholder?: string; className?: string; hide?: boolean }
  | { control: 'code'; path: string; label: string; hint?: ReactNode; required?: boolean; placeholder?: string; className?: string; hide?: boolean }
  | { control: 'number'; path: string; label: string; hint?: ReactNode; required?: boolean; placeholder?: number | string; min?: number; max?: number; className?: string; hide?: boolean }
  | { control: 'area'; path: string; label: string; hint?: ReactNode; required?: boolean; placeholder?: string; rows?: number; className?: string; hide?: boolean }
  | { control: 'duration'; path: string; label: string; hint?: ReactNode; required?: boolean; default?: string | number; base?: DurationBase; defaultUnit?: 's' | 'm' | 'h'; className?: string; hide?: boolean }
  | { control: 'onOff'; path: string; label: string; hint?: string; default?: string; hide?: boolean }
  | { control: 'check'; path: string; label: string; hint?: ReactNode; hide?: boolean }
  | { control: 'select'; path: string; label: string; hint?: ReactNode; required?: boolean; options: SelectOption[]; placeholder?: string; className?: string; hide?: boolean }
  | { control: 'effort'; path: string; label: string; hint?: ReactNode; className?: string; hide?: boolean }
  | { control: 'list'; path: string; label: string; hint?: ReactNode; placeholder?: string; addLabel?: string; className?: string; hide?: boolean }
  | { control: 'secretOrValue'; path: string; label: string; placeholder?: string; hide?: boolean }
  | { control: 'reference'; path: string; label: string; hint?: ReactNode; required?: boolean; kind: ReferenceKind; className?: string; hide?: boolean };

export function renderFieldDef(f: SpecFields, def: FieldDef, error?: string): ReactNode {
  if (def.hide) return null;
  switch (def.control) {
    case 'text':
      return f.text({ ...def, error });
    case 'code':
      return f.code({ ...def, error });
    case 'number':
      return f.number({ ...def, error });
    case 'area':
      return f.area({ ...def, error });
    case 'duration':
      return f.duration({ ...def, error });
    case 'onOff':
      return f.onOff(def);
    case 'check':
      return f.check(def);
    case 'select':
      return f.select({ ...def, error });
    case 'effort':
      return f.effort({ ...def, error });
    case 'list':
      return f.list({ ...def, error });
    case 'secretOrValue':
      return f.secretOrValue(def);
    case 'reference':
      return f.reference({ ...def, error });
  }
}

export function FieldGrid({
  f,
  fields,
  errors,
  className = 'grid grid-cols-1 sm:grid-cols-2 gap-4',
}: {
  f: SpecFields;
  fields: readonly FieldDef[];
  errors?: Record<string, string>;
  className?: string;
}) {
  return (
    <div className={className}>
      {fields.map((def) => renderFieldDef(f, def, errors?.[def.path]))}
    </div>
  );
}
