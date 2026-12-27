// Copyright Contributors to the kubeadp project
import { describe, expect, it, vi } from 'vitest';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import RulesEditor, { type RuleEntry } from '../RulesEditor';
import type { AccessAPIGroup } from '../../api/client';

const groups: AccessAPIGroup[] = [
  { name: '', resources: [{ name: 'pods', namespaced: true, verbs: ['get', 'list', 'watch', 'create', 'delete'] }] },
  { name: 'apps', resources: [{ name: 'deployments', namespaced: true, verbs: ['get', 'list', 'patch'] }] },
];
const pods: RuleEntry = { apiGroups: [''], resources: ['pods'], verbs: ['get'] };

function show(props: Partial<Parameters<typeof RulesEditor>[0]> = {}) {
  const onChange = vi.fn();
  render(<RulesEditor idPrefix="t" rules={[]} onChange={onChange} discoveryGroups={groups} {...props} />);
  return onChange;
}

describe('RulesEditor', () => {
  it('adds a rule; the API group follows from the resource', async () => {
    const user = userEvent.setup();
    const onChange = show();
    await user.click(screen.getByRole('button', { name: '+ Add Rule' }));
    await user.type(screen.getByLabelText('Resources'), 'deployments{Enter}');
    await user.click(screen.getByLabelText('patch'));
    await user.click(screen.getByRole('button', { name: 'Add Rule' }));
    expect(onChange).toHaveBeenCalledWith([{ apiGroups: ['apps'], resources: ['deployments'], verbs: ['get', 'list', 'patch'] }]);
  });

  it('Escape closes the open list and keeps the rule being written', async () => {
    const user = userEvent.setup();
    show();
    await user.click(screen.getByRole('button', { name: '+ Add Rule' }));
    await user.type(screen.getByLabelText('Resources'), 'pods{Enter}{Escape}');
    expect(screen.getByRole('button', { name: 'Add Rule' })).toBeInTheDocument();
    expect(screen.getByText('pods')).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(screen.queryByRole('button', { name: 'Add Rule' })).not.toBeInTheDocument();
  });

  it('names what is missing', async () => {
    const user = userEvent.setup();
    const onChange = show();
    await user.click(screen.getByRole('button', { name: '+ Add Rule' }));
    await user.click(screen.getByLabelText('get'));
    await user.click(screen.getByLabelText('list'));
    await user.click(screen.getByRole('button', { name: 'Add Rule' }));
    expect(screen.getByRole('alert')).toHaveTextContent('Select at least one resource.');
    expect(screen.getByRole('alert')).toHaveTextContent('Select at least one action.');
    expect(onChange).not.toHaveBeenCalled();
  });

  it('stops at the limit', () => {
    show({ max: 1, rules: [pods] });
    expect(screen.getByText('1 of at most 1')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: '+ Add Rule' })).toBeDisabled();
  });

  it('shows a rule for addresses without actions and leaves it as it is', async () => {
    const user = userEvent.setup();
    const health: RuleEntry = { nonResourceURLs: ['/healthz'], verbs: ['get'] };
    const onChange = show({ rules: [health, pods] });
    expect(screen.getByText('get on /healthz')).toBeInTheDocument();
    expect(screen.getByText('Read-Only')).toBeInTheDocument();
    await user.click(screen.getByRole('button', { name: 'Remove' }));
    expect(onChange).toHaveBeenCalledWith([health]);
  });

  it('asks where a rule applies and refuses what the caller may not create', async () => {
    const user = userEvent.setup();
    const onChange = show({ scope: { ownerNamespace: 'team-a', allowCluster: true, allowNamespaces: false } });
    await user.click(screen.getByRole('button', { name: '+ Add Rule' }));
    await user.type(screen.getByLabelText('Resources'), 'pods{Enter}');
    await user.click(screen.getByRole('button', { name: 'Add Rule' }));
    expect(screen.getByRole('alert')).toHaveTextContent('You are not permitted to create namespaced rules.');
    await user.click(screen.getByLabelText('Scope'));
    await user.click(screen.getByRole('option', { name: 'Cluster-Wide' }));
    await user.click(screen.getByRole('button', { name: 'Add Rule' }));
    expect(onChange).toHaveBeenCalledWith([{ apiGroups: [''], resources: ['pods'], verbs: ['get', 'list'] }]);
  });
});
