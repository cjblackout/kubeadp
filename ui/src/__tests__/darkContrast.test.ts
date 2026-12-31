import { describe, it, expect } from 'vitest';
import { globSync, readFileSync } from 'node:fs';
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

  it('keeps active tab and primary highlight readable in dark mode', () => {
    const bgPrimary50 = parseRgb(css, '.dark .bg-primary-50', 'background-color');
    const textPrimary800 = parseRgb(css, '.dark .text-primary-800', 'color');
    expect(contrastRatio(textPrimary800, bgPrimary50)).toBeGreaterThanOrEqual(4.5);
  });

  it('keeps muted text readable on every dark surface', () => {
    const dark = css.slice(css.indexOf('.dark {'));
    const variable = (n: number) => dark.match(new RegExp(`--stone-${n}: (\\d+) (\\d+) (\\d+)`))!.slice(1).map(Number) as [number, number, number];
    for (const surface of [[2, 6, 23], [15, 23, 42]] as [number, number, number][]) {
      expect(contrastRatio(variable(400), surface)).toBeGreaterThanOrEqual(4.5);
      expect(contrastRatio(variable(500), surface)).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('keeps muted text readable on every light surface', () => {
    const light = css.slice(0, css.indexOf('.dark {'));
    for (const n of [400, 500]) {
      const text = light.match(new RegExp(`--stone-${n}: (\\d+) (\\d+) (\\d+)`))!.slice(1).map(Number) as [number, number, number];
      expect(contrastRatio(text, [255, 255, 255])).toBeGreaterThanOrEqual(4.5);
      expect(contrastRatio(text, [245, 245, 244])).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('defines the light stone scale before the dark one, which overrides it', () => {
    expect(css.indexOf('--stone-50: 250 250 249')).toBeGreaterThan(-1);
    expect(css.indexOf('--stone-50: 250 250 249')).toBeLessThan(css.indexOf('.dark {'));
  });

  // The stone scale is inverted by variables: a dark: variant of it would be inverted twice.
  it('uses no dark: variants of the stone scale', () => {
    const root = resolve(__dirname, '..');
    const found = globSync('**/*.tsx', { cwd: root }).filter((f) =>
      /dark:[a-z:-]*-stone-/.test(readFileSync(resolve(root, f), 'utf8'))
    );
    expect(found).toEqual([]);
  });

  it('limits hover and focus colours to that state', () => {
    const rules = css.match(/\.dark \.(hover|focus)\\:[^\s,{]+/g) ?? [];
    expect(rules.length).toBeGreaterThan(0);
    expect(rules.filter((r) => !/:(hover|focus)$/.test(r.replace(/^\.dark \.(hover|focus)\\:/, '')))).toEqual([]);
  });
});
