import { describe, it, expect } from 'vitest';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';

function relativeLuminance(r: number, g: number, b: number): number {
  const [rs, gs, bs] = [r, g, b].map((c) => {
    const s = c / 255;
    return s <= 0.03928 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  });
  return 0.2126 * rs + 0.7152 * gs + 0.0722 * bs;
}

function contrastRatio(rgb1: [number, number, number], rgb2: [number, number, number]): number {
  const l1 = relativeLuminance(...rgb1);
  const l2 = relativeLuminance(...rgb2);
  const lighter = Math.max(l1, l2);
  const darker = Math.min(l1, l2);
  return (lighter + 0.05) / (darker + 0.05);
}

function parseRgb(css: string, selector: string, prop: 'background-color' | 'color'): [number, number, number] {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const re = new RegExp(`${escaped}\\s*\\{[^}]*${prop}:\\s*rgb\\((\\d+)\\s+(\\d+)\\s+(\\d+)`, 'm');
  const match = css.match(re);
  if (!match) throw new Error(`Rule not found: ${selector} -> ${prop}`);
  return [Number(match[1]), Number(match[2]), Number(match[3])];
}

describe('dark mode highlight contrast (WCAG AA >= 4.5:1)', () => {
  const css = readFileSync(resolve(__dirname, '../index.css'), 'utf8');

  it('pins explicit dark:bg-stone-800 and dark:bg-stone-900 to dark backgrounds', () => {
    const bg800 = parseRgb(css, '.dark .dark\\:bg-stone-800', 'background-color');
    const bg900 = parseRgb(css, '.dark .dark\\:bg-stone-900', 'background-color');
    const text100 = parseRgb(css, '.dark .dark\\:text-stone-100', 'color');
    const text200 = parseRgb(css, '.dark .dark\\:text-stone-200', 'color');

    expect(relativeLuminance(...bg800)).toBeLessThan(0.05);
    expect(relativeLuminance(...bg900)).toBeLessThan(0.05);
    expect(contrastRatio(text100, bg800)).toBeGreaterThanOrEqual(4.5);
    expect(contrastRatio(text200, bg900)).toBeGreaterThanOrEqual(4.5);
  });

  it('keeps active tab and primary highlight readable in dark mode', () => {
    const bgPrimary50 = parseRgb(css, '.dark .bg-primary-50', 'background-color');
    const textPrimary800 = parseRgb(css, '.dark .text-primary-800', 'color');
    expect(contrastRatio(textPrimary800, bgPrimary50)).toBeGreaterThanOrEqual(4.5);
  });
});
