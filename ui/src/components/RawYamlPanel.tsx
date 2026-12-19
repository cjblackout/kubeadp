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
    backgroundColor: '#1c1917',
    color: '#d6d3d1',
    fontSize: '12px',
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, "Liberation Mono", "Courier New", monospace',
  },
  '.cm-gutters': {
    backgroundColor: '#292524',
    color: '#78716c',
    border: 'none',
    borderRight: '1px solid #44403c',
  },
  '.cm-activeLineGutter': {
    backgroundColor: '#44403c',
  },
  '.cm-activeLine': {
    backgroundColor: '#29252480',
  },
  '&.cm-focused .cm-selectionBackground, .cm-selectionBackground': {
    backgroundColor: '#44403c !important',
  },
  '.cm-panels': {
    backgroundColor: '#1c1917',
    color: '#d6d3d1',
    borderBottom: '1px solid #292524',
  },
  '.cm-panels input': {
    backgroundColor: '#0c0a09',
    color: '#d6d3d1',
    border: '1px solid #44403c',
  },
  '.cm-panels button': {
    backgroundColor: '#292524',
    color: '#d6d3d1',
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
