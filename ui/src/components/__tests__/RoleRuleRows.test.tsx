// Copyright Contributors to the kubeadp project
import { describe, it, expect } from 'vitest';
import { render, screen } from '@testing-library/react';
import RoleRuleRows, { describeRoleDeletion } from '../RoleRuleRows';
import type { RoleItem } from '../../api/client';

const incompleteItem: RoleItem = {
  kind: 'Role',
  name: 'shared',
  namespace: 'default',
  scope: 'namespace',
  system: false,
  availableForAccess: false,
  releasedHere: true,
  usedBy: [],
  usedByIncomplete: true,
  creationTimestamp: '2026-01-01T00:00:00Z',
  resourceVersion: '1',
  rules: [],
};

describe('RoleRuleRows', () => {
  it('shows a dash for empty lists and "core" for the empty API group', () => {
    render(<RoleRuleRows rules={[{ apiGroups: [''], resources: [], verbs: [], resourceNames: [] }]} />);
    expect(screen.getByText('core')).toBeInTheDocument();
    expect(screen.getAllByText('—').length).toBeGreaterThanOrEqual(1);
    expect(screen.queryByText('*')).toBeNull();
  });

  it('describes a deletion with an incomplete user list without claiming it is unused', () => {
    const { container } = render(<div>{describeRoleDeletion(incompleteItem)}</div>);
    expect(container.textContent).toMatch(/incomplete/);
    expect(container.textContent).not.toMatch(/No session, job or cron job/);
  });

  it('describes a deletion with known users', () => {
    const { container } = render(
      <div>
        {describeRoleDeletion({ ...incompleteItem, usedBy: [{ kind: 'Job', name: 'cfg-reader-job', namespace: 'default' }] })}
      </div>,
    );
    expect(container.textContent).toMatch(/cfg-reader-job/);
    expect(container.textContent).toMatch(/job/);
  });
});
