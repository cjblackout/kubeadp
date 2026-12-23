import { LineCounter, isMap, isPair, isScalar, isSeq, parseDocument, type Node } from 'yaml';

export interface OpenAPISchemaNode {
  type?: string;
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

function lineOf(node: Node | null | undefined, lineCounter: LineCounter): number {
  const offset = node?.range?.[0];
  if (typeof offset !== 'number') return 1;
  return lineCounter.linePos(offset).line;
}

function formatPath(base: string, key: string | number): string {
  if (typeof key === 'number') return `${base}[${key}]`;
  return base ? `${base}.${key}` : key;
}

function validateNode(
  node: Node | null | undefined,
  schema: OpenAPISchemaNode,
  path: string,
  lineCounter: LineCounter,
  errors: YamlValidationError[],
): void {
  if (!node) return;
  const line = lineOf(node, lineCounter);

  // Kubernetes int-or-string accepts either integer or string
  if (schema['x-kubernetes-int-or-string']) {
    if (!isScalar(node)) {
      errors.push({ line, path: path || 'value', message: 'Expected a string or integer value.' });
      return;
    }
    const v = node.value;
    if (typeof v !== 'string' && typeof v !== 'number') {
      errors.push({ line, path: path || 'value', message: 'Expected a string or integer value.' });
    }
    return;
  }

  // Open free-form objects
  if (schema['x-kubernetes-preserve-unknown-fields'] && !schema.properties) {
    return;
  }

  if (schema.type === 'object' || schema.properties) {
    if (!isMap(node)) {
      errors.push({ line, path: path || 'value', message: 'Expected a YAML mapping (object).' });
      return;
    }

    const seenKeys = new Set<string>();
    for (const pair of node.items) {
      if (!isPair(pair)) continue;
      const keyName = isScalar(pair.key) ? String(pair.key.value) : '';
      const keyLine = lineOf(pair.key as Node | undefined, lineCounter);
      if (seenKeys.has(keyName)) {
        errors.push({
          line: keyLine,
          path: formatPath(path, keyName),
          message: `Duplicate key "${keyName}".`,
        });
        continue;
      }
      seenKeys.add(keyName);

      const childPath = formatPath(path, keyName);
      if (schema.properties && keyName in schema.properties) {
        validateNode(pair.value as Node | null, schema.properties[keyName], childPath, lineCounter, errors);
      } else if (schema.additionalProperties && typeof schema.additionalProperties === 'object') {
        validateNode(pair.value as Node | null, schema.additionalProperties, childPath, lineCounter, errors);
      } else if (schema.additionalProperties === false || (schema.properties && !schema['x-kubernetes-preserve-unknown-fields'])) {
        errors.push({
          line: keyLine,
          path: childPath,
          message: `Unknown field "${keyName}".`,
        });
      }
    }

    if (schema.required) {
      for (const req of schema.required) {
        if (!seenKeys.has(req)) {
          errors.push({
            line,
            path: formatPath(path, req),
            message: `Missing required field "${req}".`,
          });
        }
      }
    }
    return;
  }

  if (schema.type === 'array') {
    if (!isSeq(node)) {
      errors.push({ line, path: path || 'value', message: 'Expected a YAML list (array).' });
      return;
    }
    if (schema.items) {
      node.items.forEach((item, idx) => {
        validateNode(item as Node | null, schema.items!, formatPath(path, idx), lineCounter, errors);
      });
    }
    return;
  }

  if (!isScalar(node)) {
    errors.push({
      line,
      path: path || 'value',
      message: `Expected a ${schema.type || 'scalar'} value.`,
    });
    return;
  }

  const val = node.value;
  if (val === null || val === undefined) return;

  switch (schema.type) {
    case 'string':
      if (typeof val !== 'string') {
        errors.push({ line, path: path || 'value', message: 'Expected a string value.' });
      }
      break;
    case 'boolean':
      if (typeof val !== 'boolean') {
        errors.push({ line, path: path || 'value', message: 'Expected true or false.' });
      }
      break;
    case 'integer':
      if (typeof val !== 'number' || !Number.isInteger(val)) {
        errors.push({ line, path: path || 'value', message: 'Expected an integer.' });
      } else {
        if (schema.minimum !== undefined && val < schema.minimum) {
          errors.push({ line, path: path || 'value', message: `Must be at least ${schema.minimum}.` });
        }
        if (schema.maximum !== undefined && val > schema.maximum) {
          errors.push({ line, path: path || 'value', message: `Must be at most ${schema.maximum}.` });
        }
      }
      break;
    case 'number':
      if (typeof val !== 'number' || Number.isNaN(val)) {
        errors.push({ line, path: path || 'value', message: 'Expected a number.' });
      } else {
        if (schema.minimum !== undefined && val < schema.minimum) {
          errors.push({ line, path: path || 'value', message: `Must be at least ${schema.minimum}.` });
        }
        if (schema.maximum !== undefined && val > schema.maximum) {
          errors.push({ line, path: path || 'value', message: `Must be at most ${schema.maximum}.` });
        }
      }
      break;
  }

  if (schema.enum && !schema.enum.includes(val)) {
    errors.push({
      line,
      path: path || 'value',
      message: `Must be one of: ${schema.enum.map(String).join(', ')}.`,
    });
  }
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
    validateNode(doc.contents, schema, '', lineCounter, errors);
  }

  return {
    valid: errors.length === 0,
    value: doc.toJS(),
    errors,
  };
}
