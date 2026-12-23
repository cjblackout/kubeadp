// Copyright Contributors to the kubeadp project
import React from 'react';
import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import type { A2APolicyItem, A2APrincipalSelector } from '../../../api/client';
import {
  ActionChips,
  EffectBadge,
  ExpiresCell,
  SelectorChips,
  AnyChip,
} from '../chips';

const wrap = (node: React.ReactNode) =>
  render(
    <MemoryRouter>
      <div>{node}</div>
    </MemoryRouter>
  );

const policy = (over: Partial<A2APolicyItem> = {}): A2APolicyItem => ({
  name: 'team-platform',
  namespace: 'agents',
  spec: { rules: [] },
  ready: true,
  createdAt: '2026-12-01T00:00:00Z',
  ...over,
});

describe('chips', () => {
  it('renders effect badges', () => {
    wrap(<EffectBadge effect="Allow" />);
    expect(screen.getByText('Allow')).toBeInTheDocument();
    wrap(<EffectBadge effect="Deny" />);
    expect(screen.getByText('Deny')).toBeInTheDocument();
  });

  it('renders an Any chip for an empty selector', () => {
    wrap(<SelectorChips selector={undefined} />);
    expect(screen.getByText('Any')).toBeInTheDocument();
  });

  it('renders one chip per attribute', () => {
    const sel: A2APrincipalSelector = { team: 'platform', agent: 'reviewer', role: 'worker' };
    wrap(<SelectorChips selector={sel} />);
    expect(screen.getByText('team: platform')).toBeInTheDocument();
    expect(screen.getByText('agent: reviewer')).toBeInTheDocument();
    expect(screen.getByText('role: worker')).toBeInTheDocument();
  });

  it('shows All for an empty action list and collapses long lists', () => {
    wrap(<ActionChips actions={[]} />);
    expect(screen.getByText('All')).toBeInTheDocument();
    wrap(<ActionChips actions={['send', 'reply', 'read-task', 'list']} />);
    expect(screen.getByText('send')).toBeInTheDocument();
    expect(screen.getByText('reply')).toBeInTheDocument();
    expect(screen.getByText('+2')).toBeInTheDocument();
  });

  it('renders Never for a rule without a ttl', () => {
    wrap(<ExpiresCell policy={policy()} rule={{ name: 'r', effect: 'Allow' }} />);
    expect(screen.getByText('Never')).toBeInTheDocument();
  });

  it('renders the Any chip on its own', () => {
    wrap(<AnyChip />);
    expect(screen.getByText('Any')).toBeInTheDocument();
  });
});
