// Test-only Vite plugin (ui/test/mark-controls.ts). It is wired into
// vitest.config.ts and therefore runs only under Vitest — never in the
// production webpack build and never under `tsc`. It stamps every interactive
// element React renders with a stable data-src="<file> <Tag>#<n>" identity:
//
//   - <file> is the component source path relative to the ui/ root,
//   - <Tag> is the JSX element tag (button, a, input, select, textarea, or the
//     element that carries a role= attribute),
//   - #<n> is the ordinal of that tag inside its file.
//
// React forwards data-* attributes to the DOM for native elements, so the
// stamp appears on the rendered element and an offline jsdom walk can build a
// deterministic control map and detect controls that no rendered state reaches
// (a data-src in the source inventory that never appears in any state is either
// a mock-data gap or dead code).
//
// The transform is a pure text splice at the JSX tag offset: the original
// source is preserved byte-for-byte except for the injected attribute, so it
// cannot reformat or break the file. A side-channel virtual module
// `mark-controls-inventory` exposes the full source inventory so the walk can
// compute the never-reached set.

import type { Plugin } from 'vite';
import ts from 'typescript';

const INTERACTIVE_TAGS = new Set(['button', 'a', 'input', 'select', 'textarea']);
const VIRTUAL = 'mark-controls-inventory';

// The accumulated source inventory: one entry per injected data-src, in no
// particular order. Imported late by the walk so it is complete by the time the
// whole App module graph has been transformed.
const inventory: Array<{ id: string; file: string; tag: string; n: number }> = [];

function isTsxOpen(node: ts.Node): node is ts.JsxOpeningElement {
  return ts.isJsxOpeningElement(node);
}

function jsxAttrName(p: ts.JsxAttributeLike): string {
  if (p.kind === ts.SyntaxKind.JsxAttribute) return (p as ts.JsxAttribute).name.getText();
  return '';
}

export function markControls(): Plugin {
  return {
    name: 'mark-controls',
    enforce: 'pre',
    resolveId(id) {
      if (id === VIRTUAL) return '\0' + VIRTUAL;
      return undefined;
    },
    load(id) {
      if (id === '\0' + VIRTUAL) {
        return `export const inventory = ${JSON.stringify(inventory)}; export default inventory;`;
      }
      return undefined;
    },
    transform(code, id) {
      if (!id.endsWith('.tsx')) return undefined;
      if (!code) return undefined;
      const sf = ts.createSourceFile(id, code, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);

      // Stable, short file identity: relative path from the ui/ root.
      const cwd = process.cwd();
      let rel = id;
      if (id.startsWith(cwd)) rel = id.slice(cwd.length + 1);
      rel = rel.replace(/\\/g, '/');

      const counts = new Map<string, number>();
      const edits: Array<{ pos: number; text: string }> = [];
      let added = false;

      const visit = (node: ts.Node): void => {
        if (isTsxOpen(node)) {
          const tag = node.tagName.getText();
          let hasRole = false;
          let hasSrc = false;
          for (const p of node.attributes.properties) {
            const name = jsxAttrName(p);
            if (name === 'role') hasRole = true;
            if (name === 'data-src') hasSrc = true;
          }
          if ((INTERACTIVE_TAGS.has(tag) || hasRole) && !hasSrc) {
            const n = (counts.get(tag) || 0) + 1;
            counts.set(tag, n);
            const srcId = `${rel} ${tag}#${n}`;
            inventory.push({ id: srcId, file: rel, tag, n });
            edits.push({ pos: node.tagName.end, text: ` data-src="${srcId}"` });
            added = true;
          }
        }
        ts.forEachChild(node, visit);
      };
      visit(sf);

      if (!added) return undefined;

      // Splice from the highest offset down so earlier offsets stay valid.
      edits.sort((a, b) => b.pos - a.pos);
      let out = code;
      for (const e of edits) {
        out = out.slice(0, e.pos) + e.text + out.slice(e.pos);
      }
      return { code: out, map: null };
    },
  };
}
