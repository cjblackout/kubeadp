// Single-color SVG paths for engine and provider marks.
// Source: @lobehub/icons-static-svg 1.107.0 (MIT License).
// No network loading and no runtime dependency on the icon package.

export const ENGINE_SVG_PATHS = {
  // Claude Code mark
  'claude-code':
    'M20.998 10.949H24v3.102h-3v3.028h-1.487V20H18v-2.921h-1.487V20H15v-2.921H9V20H7.488v-2.921H6V20H4.487v-2.921H3V14.05H0V10.95h3V5h17.998v5.949zM6 10.949h1.488V8.102H6v2.847zm10.51 0H18V8.102h-1.49v2.847z',
  // Antigravity mark
  antigravity:
    'M21.751 22.607c1.34 1.005 3.35.335 1.508-1.508C17.73 15.74 18.904 1 12.037 1 5.17 1 6.342 15.74.815 21.1c-2.01 2.009.167 2.511 1.507 1.506 5.192-3.517 4.857-9.714 9.715-9.714 4.857 0 4.522 6.197 9.714 9.715z',
  // OpenCode mark
  opencode: 'M16 6H8v12h8V6zm4 16H4V2h16v20z',
} as const;

export type KnownEngineLogoId = keyof typeof ENGINE_SVG_PATHS;

export function resolveEngineLogoPath(engine?: string | null): string | null {
  if (!engine) return null;
  const key = engine.trim().toLowerCase();
  if (key === 'anthropic' || key === 'claude-code' || key === 'claude') {
    return ENGINE_SVG_PATHS['claude-code'];
  }
  if (key === 'antigravity' || key === 'agy') {
    return ENGINE_SVG_PATHS.antigravity;
  }
  if (key === 'opencode') {
    return ENGINE_SVG_PATHS.opencode;
  }
  return null;
}
