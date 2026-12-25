// Single-color SVG paths for engine and provider marks.
// Source: @lobehub/icons-static-svg 1.107.0 (MIT License).
// No network loading and no runtime dependency on the icon package.

export const ENGINE_SVG_PATHS = {
  // Anthropic mark (used for Claude Code)
  'claude-code':
    'M13.827 3.52h3.603L24 20h-3.603l-6.57-16.48zm-7.258 0h3.767L16.906 20h-3.674l-1.343-3.461H5.017l-1.344 3.46H0L6.57 3.522zm4.132 9.959L8.453 7.687 6.205 13.48H10.7z',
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
