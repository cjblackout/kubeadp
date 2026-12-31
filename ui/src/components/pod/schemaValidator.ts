import { Validator, type InstanceType, type OutputUnit, type Schema } from '@cfworker/json-schema';
import { LineCounter, isMap, isNode, isScalar, parseDocument, type Document } from 'yaml';

export interface OpenAPISchemaNode {
  type?: InstanceType;
  description?: string;
  properties?: Record<string, OpenAPISchemaNode>;
  required?: string[];
  enum?: unknown[];
  items?: OpenAPISchemaNode;
  additionalProperties?: boolean | OpenAPISchemaNode;
  minimum?: number;
  maximum?: number;
  'x-kubernetes-int-or-string'?: boolean;
  'x-kubernetes-preserve-unknown-fields'?: boolean;
}

export interface YamlValidationError {
  line: number;
  path: string;
  message: string;
}

export interface YamlValidationResult {
  valid: boolean;
  value: unknown;
  errors: YamlValidationError[];
}

/**
 * Traverses an OpenAPI v3 schema using dotted property segments.
 * Use `'[]'` to descend into an array's `items` schema.
 */
export function resolveSchemaPath(
  root: OpenAPISchemaNode | undefined,
  segments: readonly string[],
): OpenAPISchemaNode | undefined {
  let current = root;
  for (const seg of segments) {
    if (!current) return undefined;
    if (seg === '[]') {
      current = current.items;
    } else if (current.properties && seg in current.properties) {
      current = current.properties[seg];
    } else if (
      current.additionalProperties &&
      typeof current.additionalProperties === 'object'
    ) {
      current = current.additionalProperties;
    } else {
      return undefined;
    }
  }
  return current;
}

/** The OpenAPI schema of a CRD as JSON Schema: undeclared fields are errors. */
function toJsonSchema(node: OpenAPISchemaNode): Schema {
  const {
    'x-kubernetes-int-or-string': intOrString,
    'x-kubernetes-preserve-unknown-fields': open,
    properties,
    items,
    additionalProperties,
    ...rest
  } = node;
  const schema: Schema = { ...rest };
  if (intOrString) schema.type = ['integer', 'string'];
  if (items) schema.items = toJsonSchema(items);
  if (properties) {
    schema.properties = Object.fromEntries(
      Object.entries(properties).map(([name, child]) => [name, toJsonSchema(child)]),
    );
  }
  if (additionalProperties && typeof additionalProperties === 'object') {
    schema.additionalProperties = toJsonSchema(additionalProperties);
  } else if (additionalProperties === false || (properties && !open)) {
    schema.additionalProperties = false;
  }
  return schema;
}

/** Keywords that only repeat that something below them is wrong. */
const WRAPPER_KEYWORDS = new Set(['properties', 'additionalProperties', 'items', 'anyOf', 'allOf']);

function lineOf(doc: Document, path: (string | number)[], lineCounter: LineCounter): number {
  // An unknown field is reported where its name is, not where its value starts.
  const parent = path.length > 1 ? doc.getIn(path.slice(0, -1), true) : doc.contents;
  const key = isMap(parent)
    ? parent.items.find((p) => isScalar(p.key) && String(p.key.value) === String(path[path.length - 1]))?.key
    : undefined;
  const node = key ?? (path.length > 0 ? doc.getIn(path, true) : doc.contents) ?? parent;
  const offset = isNode(node) ? node.range?.[0] : undefined;
  return offset === undefined ? 1 : lineCounter.linePos(offset).line;
}

function toError(unit: OutputUnit, doc: Document, lineCounter: LineCounter): YamlValidationError {
  const path = unit.instanceLocation
    .split('/')
    .slice(1)
    .map((s) => decodeURIComponent(s).replace(/~1/g, '/').replace(/~0/g, '~'))
    .map((s) => (/^\d+$/.test(s) ? Number(s) : s));
  const line = lineOf(doc, path, lineCounter);
  let message = unit.error;
  if (unit.keyword === 'false') message = `Unknown field "${path[path.length - 1]}".`;
  if (unit.keyword === 'required') {
    const field = /"(.+)"/.exec(unit.error)?.[1] ?? '';
    message = `Missing required field "${field}".`;
    path.push(field);
  }
  return {
    line,
    path: path.reduce<string>(
      (out, s) => (typeof s === 'number' ? `${out}[${s}]` : out ? `${out}.${s}` : s),
      '',
    ),
    message,
  };
}

/**
 * Parses a YAML snippet with line tracking and validates it against an optional
 * OpenAPI v3 schema node. Empty input parses to `undefined` with no errors.
 */
export function validateYamlAgainstSchema(
  text: string,
  schema?: OpenAPISchemaNode,
): YamlValidationResult {
  const trimmed = text.trim();
  if (!trimmed) {
    return { valid: true, value: undefined, errors: [] };
  }

  const lineCounter = new LineCounter();
  const doc = parseDocument(text, { lineCounter });
  const errors: YamlValidationError[] = [];

  for (const err of doc.errors) {
    const pos = err.linePos?.[0]?.line ?? 1;
    errors.push({ line: pos, path: '', message: err.message.split('\n')[0] });
  }

  if (errors.length > 0) {
    return { valid: false, value: undefined, errors };
  }

  if (schema && doc.contents) {
    const { errors: found } = new Validator(toJsonSchema(schema), '7', false).validate(doc.toJS());
    errors.push(
      ...found
        .filter((unit) => !WRAPPER_KEYWORDS.has(unit.keyword))
        .map((unit) => toError(unit, doc, lineCounter)),
    );
  }

  return {
    valid: errors.length === 0,
    value: doc.toJS(),
    errors,
  };
}
