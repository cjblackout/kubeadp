// Copyright Contributors to the kubeadp project
import { describe, expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import RulesEditor from '../RulesEditor';
import type { AccessAPIGroup } from '../../api/client';

const groups: AccessAPIGroup[] = [
  { name: '', resources: [{ name: 'pods', namespaced: true, verbs: ['get', 'list', 'watch', 'create', 'delete'] }] },
];

function renderEditor(props: Partial<Parameters<typeof RulesEditor>[0]> = {}) {
  return render(
    <RulesEditor
      idPrefix="t"
      title="Custom Rules"
      rules={[]}
      onChange={vi.fn()}
      discoveryGroups={groups}
      {...props}
    />,
  );
}

describe('RulesEditor', () => {
  it('shows the empty state with an explicit limit', () => {
    renderEditor({ maxEntries: 12 });
    expect(screen.getByText('0 of 12 used')).toBeInTheDocument();
    expect(screen.getByText('No rules added.')).toBeInTheDocument();
  });

  it('renders an existing rule and its count with an explicit limit', () => {
    renderEditor({ maxEntries: 12, rules: [{ apiGroups: [''], resources: ['pods'], verbs: ['get'] }] });
    expect(screen.getByText('1 of 12 used')).toBeInTheDocument();
    expect(screen.queryByText('No rules added.')).not.toBeInTheDocument();
  });

  it('has no limit and no count when maxEntries is omitted (roles)', () => {
    const many = Array.from({ length: 13 }, (_, i) => ({
      apiGroups: [''],
      resources: [`res${i}`],
      verbs: ['get'],
    }));
    renderEditor({ rules: many });
    // No "N of M used" counter and no "Maximum of …" message for an unlimited editor.
    expect(screen.queryByText(/of \d+ used/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Maximum of/)).not.toBeInTheDocument();
  });

  it('renders a non-resource rule read-only in its place', () => {
    renderEditor({
      rules: [
        { nonResourceURLs: ['/healthz'], verbs: ['get'] },
        { apiGroups: [''], resources: ['pods'], verbs: ['get'] },
      ],
    });
    // The non-resource rule keeps its position and is shown (desktop + mobile lists).
    expect(screen.getAllByText('get on /healthz').length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText('Read-only').length).toBeGreaterThanOrEqual(1);
    // Only the single resource rule is editable: exactly two Edit buttons (desktop + mobile).
    expect(screen.getAllByRole('button', { name: 'Edit' })).toHaveLength(2);
  });

  it('blocks namespaced rules without permission', () => {
    renderEditor({ scoped: true, ownerNamespace: 'default', canEscalateRole: false });
    expect(screen.getByText('You cannot create namespaced rules in this namespace.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Add Rule' })).toBeDisabled();
  });
});
