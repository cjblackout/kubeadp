import React, { useContext, useEffect, useId, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import CodeMirror from '@uiw/react-codemirror';
import { yaml as yamlLang } from '@codemirror/lang-yaml';
import { stringify as stringifyYaml } from 'yaml';
import { api } from '../../api/client';
import { InvalidYamlContext } from './invalidYaml';
import {
  resolveSchemaPath,
  validateYamlAgainstSchema,
  type OpenAPISchemaNode,
} from './schemaValidator';
import { podButtonSecondaryClass, podHelpClass, podLabelClass } from './styles';

export interface StructuredFieldProps {
  /** Human-readable Title Case label for this field. */
  label: string;
  /** Short sentence-case description of what this field configures. */
  description?: string;
  /** CRD kind to fetch the OpenAPI schema for (e.g. 'Agent', 'AgentTemplate'). */
  schemaKind: 'Agent' | 'AgentTemplate';
  /** Path segments under `spec` in the CRD schema (use `'[]'` for array items). */
  schemaPath: readonly string[];
  /** Current value (object, array, or undefined). */
  value: unknown;
  /** Called with the parsed YAML value when valid, or undefined when cleared. */
  onChange: (value: unknown) => void;
  /** Optional short YAML example shown in a collapsible hint. */
  example?: string;
  /** Optional schema override (useful in unit tests). */
  schemaOverride?: OpenAPISchemaNode;
  /** Optional minimum editor height. */
  minHeight?: string;
  id?: string;
  disabled?: boolean;
}

function serializeValue(value: unknown): string {
  if (value === undefined || value === null) return '';
  if (typeof value === 'object' && Object.keys(value as object).length === 0) return '';
  try {
    return stringifyYaml(value, { indent: 2 }).trimEnd();
  } catch {
    return '';
  }
}

export default function StructuredField({
  label,
  description,
  schemaKind,
  schemaPath,
  value,
  onChange,
  example,
  schemaOverride,
  minHeight = '120px',
  id,
  disabled = false,
}: StructuredFieldProps) {
  const fieldId = useId();
  const setInvalidYaml = useContext(InvalidYamlContext);
  const [text, setText] = useState(() => serializeValue(value));
  const [showExample, setShowExample] = useState(false);
  const [lastEmittedJson, setLastEmittedJson] = useState(() => JSON.stringify(value ?? null));

  // Sync external value changes (e.g. initial load or reset) without clobbering user typing.
  useEffect(() => {
    const incomingJson = JSON.stringify(value ?? null);
    if (incomingJson !== lastEmittedJson) {
      setLastEmittedJson(incomingJson);
      setText(serializeValue(value));
    }
  }, [value, lastEmittedJson]);

  const { data: schemaResponse } = useQuery({
    queryKey: ['crd-schema', schemaKind],
    queryFn: () => api.getSchema(schemaKind),
    enabled: !schemaOverride,
    staleTime: 5 * 60_000,
    retry: false,
  });

  const fieldSchema = useMemo(() => {
    if (schemaOverride) return schemaOverride;
    return resolveSchemaPath(schemaResponse?.schema, schemaPath);
  }, [schemaOverride, schemaResponse, schemaPath]);

  const validation = useMemo(
    () => validateYamlAgainstSchema(text, fieldSchema),
    [text, fieldSchema],
  );

  // A form may hand down a new callback on every render; that is no reason to report again.
  const report = useRef(setInvalidYaml);
  report.current = setInvalidYaml;
  useEffect(() => {
    if (validation.valid) return;
    report.current?.((fields) => ({ ...fields, [fieldId]: label }));
    return () => report.current?.(({ [fieldId]: _fixed, ...others }) => others);
  }, [validation.valid, fieldId, label]);

  const handleChange = (nextText: string) => {
    setText(nextText);
    const result = validateYamlAgainstSchema(nextText, fieldSchema);
    if (result.valid) {
      const nextJson = JSON.stringify(result.value ?? null);
      setLastEmittedJson(nextJson);
      onChange(result.value);
    }
  };

  const handleClear = () => {
    setText('');
    setLastEmittedJson(JSON.stringify(null));
    onChange(undefined);
  };

  const handleUseExample = () => {
    if (!example) return;
    handleChange(example);
  };

  const isDark =
    typeof document !== 'undefined' && document.documentElement.classList.contains('dark');

  return (
    <div id={id} className="space-y-1.5" data-testid={`structured-field-${schemaPath.join('-')}`}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <span className={podLabelClass}>{label}</span>
          {description && <p className={podHelpClass}>{description}</p>}
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          {example && (
            <button
              type="button"
              className={podButtonSecondaryClass}
              onClick={() => setShowExample((s) => !s)}
            >
              {showExample ? 'Hide Example' : 'Show Example'}
            </button>
          )}
          {text.trim().length > 0 && !disabled && (
            <button
              type="button"
              className={podButtonSecondaryClass}
              onClick={handleClear}
            >
              Clear
            </button>
          )}
        </div>
      </div>

      {showExample && example && (
        <div className="rounded-lg border border-stone-200 bg-stone-50 p-2.5 text-xs">
          <div className="flex items-center justify-between gap-2 mb-1">
            <span className="font-medium text-stone-600">Example YAML</span>
            {!disabled && (
              <button
                type="button"
                className="text-primary-600 dark:text-primary-400 hover:underline font-medium"
                onClick={handleUseExample}
              >
                Insert Example
              </button>
            )}
          </div>
          <pre className="font-mono text-stone-700 whitespace-pre-wrap overflow-x-auto">
            {example}
          </pre>
        </div>
      )}

      <div
        className={`rounded-lg border overflow-hidden ${
          validation.valid
            ? 'border-stone-200 focus-within:border-primary-500'
            : 'border-red-400 dark:border-red-500'
        }`}
      >
        <CodeMirror
          value={text}
          onChange={handleChange}
          extensions={[yamlLang()]}
          theme={isDark ? 'dark' : 'light'}
          editable={!disabled}
          basicSetup={{
            lineNumbers: true,
            foldGutter: false,
            highlightActiveLine: true,
          }}
          minHeight={minHeight}
          aria-label={label}
        />
      </div>

      {!validation.valid && (
        <ul
          role="alert"
          className="rounded-lg border border-red-200 dark:border-red-900/50 bg-red-50 dark:bg-red-950/30 px-3 py-2 space-y-1"
        >
          {validation.errors.map((err, idx) => (
            <li key={`${err.line}-${err.path}-${idx}`} className="text-xs text-red-700 dark:text-red-300 font-mono">
              Line {err.line}
              {err.path ? ` (${err.path})` : ''}: {err.message}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
