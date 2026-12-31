import { useMemo } from 'react';
import CodeMirror from '@uiw/react-codemirror';
import { yaml as yamlLang } from '@codemirror/lang-yaml';
import { EditorView } from '@codemirror/view';

export interface RawYamlPanelProps {
  value: string;
  height?: string;
  maxHeight?: string;
}

const darkTheme = EditorView.theme({
  '&': {
    backgroundColor: 'rgb(var(--stone-900))',
    color: 'rgb(var(--stone-300))',
    fontSize: '12px',
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", "Courier New", monospace',
  },
  '.cm-gutters': {
    backgroundColor: 'rgb(var(--stone-800))',
    color: 'rgb(var(--stone-500))',
    border: 'none',
    borderRight: '1px solid rgb(var(--stone-700))',
  },
  '.cm-activeLineGutter': {
    backgroundColor: 'rgb(var(--stone-700))',
  },
  '.cm-activeLine': {
    backgroundColor: 'rgb(var(--stone-800) / 0.5)',
  },
  '&.cm-focused .cm-selectionBackground, .cm-selectionBackground': {
    backgroundColor: 'rgb(var(--stone-700)) !important',
  },
  '.cm-panels': {
    backgroundColor: 'rgb(var(--stone-900))',
    color: 'rgb(var(--stone-300))',
    borderBottom: '1px solid rgb(var(--stone-800))',
  },
  '.cm-panels input': {
    backgroundColor: 'rgb(var(--stone-950))',
    color: 'rgb(var(--stone-300))',
    border: '1px solid rgb(var(--stone-700))',
  },
  '.cm-panels button': {
    backgroundColor: 'rgb(var(--stone-800))',
    color: 'rgb(var(--stone-300))',
  },
  '.cm-searchMatch': {
    backgroundColor: '#854d0e80',
  },
  '.cm-searchMatch.cm-searchMatch-selected': {
    backgroundColor: '#a16207',
  },
});

/**
 * Read-only YAML viewer backed by CodeMirror.
 */
function RawYamlPanel({ value, height = '100%', maxHeight }: RawYamlPanelProps) {
  const readOnlyExtensions = useMemo(
    () => [yamlLang(), darkTheme, EditorView.editable.of(false)],
    []
  );

  return (
    <div className="always-dark h-full bg-stone-900 text-stone-200 font-mono yaml-editor">
      <CodeMirror
        value={value}
        extensions={readOnlyExtensions}
        theme="dark"
        editable={false}
        readOnly={true}
        height={height}
        maxHeight={maxHeight}
        basicSetup={{
          lineNumbers: true,
          foldGutter: true,
          highlightActiveLine: false,
          searchKeymap: true,
        }}
      />
    </div>
  );
}

export default RawYamlPanel;
