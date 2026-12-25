import React from 'react';
import fs from 'node:fs';
import path from 'node:path';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import EngineLabel, { EngineLogo } from '../EngineLabel';
import Select from '../Select';

describe('EngineLabel and EngineLogo', () => {
  it('renders decorative 1em currentColor SVG beside name for all known engines', () => {
    const cases: Array<[string, string]> = [
      ['opencode', 'OpenCode'],
      ['antigravity', 'Antigravity'],
      ['claude-code', 'Claude Code'],
    ];

    for (const [id, name] of cases) {
      const { container, unmount } = render(<EngineLabel engine={id} />);
      expect(screen.getByText(name)).toBeInTheDocument();
      const svg = container.querySelector('svg');
      expect(svg).toBeInTheDocument();
      expect(svg).toHaveAttribute('aria-hidden', 'true');
      expect(svg).toHaveAttribute('fill', 'currentColor');
      expect(svg).toHaveAttribute('width', '1em');
      expect(svg).toHaveAttribute('height', '1em');
      expect(svg?.querySelector('title')).toBeNull();
      unmount();
    }
  });

  it('renders unknown engine name without a logo', () => {
    const { container } = render(<EngineLabel engine="custom-engine" />);
    expect(screen.getByText('custom-engine')).toBeInTheDocument();
    expect(container.querySelector('svg')).toBeNull();
  });

  it('sets role="img" and aria-label when EngineLogo stands alone', () => {
    render(<EngineLogo engine="claude-code" decorative={false} />);
    expect(screen.getByRole('img', { name: 'Claude Code' })).toBeInTheDocument();
  });

  it('maps anthropic provider id to the Claude Code logo mark', () => {
    const { container: a } = render(<EngineLogo engine="anthropic" />);
    const { container: c } = render(<EngineLogo engine="claude-code" />);
    expect(a.querySelector('path')?.getAttribute('d')).toBe(
      c.querySelector('path')?.getAttribute('d'),
    );
  });

  it('renders icons inside Select options and chosen value without changing accessible names', () => {
    const onChange = vi.fn();
    render(
      <Select
        aria-label="Engine"
        value="claude-code"
        onChange={onChange}
        options={[
          { value: 'opencode', label: 'OpenCode', icon: <EngineLogo engine="opencode" /> },
          { value: 'claude-code', label: 'Claude Code', icon: <EngineLogo engine="claude-code" /> },
          { value: 'antigravity', label: 'Antigravity', icon: <EngineLogo engine="antigravity" /> },
        ]}
      />,
    );

    const trigger = screen.getByRole('button', { name: 'Engine' });
    expect(trigger).toHaveTextContent('Claude Code');
    expect(trigger.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');

    fireEvent.click(trigger);
    const option = screen.getByRole('option', { name: 'Antigravity' });
    expect(option.querySelector('svg')).toHaveAttribute('aria-hidden', 'true');
  });

  it('forbids direct JSX {engineDisplayName(...)} outside EngineLabel', () => {
    const srcRoot = path.resolve(__dirname, '../..');
    const dirs = [path.join(srcRoot, 'components'), path.join(srcRoot, 'pages')];
    const violations: string[] = [];

    const walk = (dir: string) => {
      for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) {
          if (entry.name === '__tests__') continue;
          walk(full);
          continue;
        }
        if (!full.endsWith('.tsx')) continue;
        if (entry.name === 'EngineLabel.tsx') continue;
        const lines = fs.readFileSync(full, 'utf8').split('\n');
        lines.forEach((line, idx) => {
          // Allow option objects ({ value, label: engineDisplayName(...), icon: <EngineLogo /> })
          // and forbid bare JSX expressions like >{engineDisplayName(...)} or ? engineDisplayName(...) :
          if (/^\s*\{[^{}]*engineDisplayName\(/.test(line) && !/label:\s*engineDisplayName\(/.test(line)) {
            violations.push(`${path.relative(srcRoot, full)}:${idx + 1}: ${line.trim()}`);
          }
        });
      }
    };

    for (const d of dirs) walk(d);
    expect(violations).toEqual([]);
  });
});
