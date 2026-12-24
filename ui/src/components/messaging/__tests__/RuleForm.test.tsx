import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../../contexts/ToastContext';
import RuleForm, { type RuleFormInitial } from '../RuleForm';

const INITIAL: RuleFormInitial = {
  name: 'review-allow',
  effect: 'Allow',
  from: [{ kind: 'team', value: 'team-a' }],
  to: [],
  actions: [],
  when: '',
  ttl: '',
};

function renderForm(onSave: () => Promise<void> = vi.fn().mockResolvedValue(undefined)) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <RuleForm
          mode="create"
          namespace="default"
          namespaces={['default']}
          initial={INITIAL}
          onClose={vi.fn()}
          onSave={onSave}
        />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

/** Switches the first source attribute row from Team to Agent. */
function switchSourceToAgent() {
  fireEvent.click(screen.getByLabelText('Source: attribute 1 type'));
  fireEvent.click(screen.getByRole('option', { name: 'Agent' }));
}

describe('RuleForm attribute rows', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('keeps the kind change when switching an attribute row type', () => {
    renderForm();
    // The source row starts as a Team reference picker.
    expect(screen.getByLabelText('Source: team 1')).toBeTruthy();

    switchSourceToAgent();

    // The kind change must survive: the row now shows the Agent picker.
    expect(screen.getByLabelText('Source: agent 1')).toBeTruthy();
    expect(screen.queryByLabelText('Source: team 1')).toBeNull();
  });

  it('submits the rule with the kind the user selected', async () => {
    const onSave = vi.fn().mockResolvedValue(undefined);
    renderForm(onSave);
    expect(screen.getByLabelText('Source: team 1')).toBeTruthy();

    switchSourceToAgent();
    expect(screen.getByLabelText('Source: agent 1')).toBeTruthy();

    // Enter a custom agent name.
    fireEvent.click(screen.getByLabelText('Source: agent 1'));
    fireEvent.click(screen.getByRole('option', { name: 'Other...' }));
    fireEvent.change(screen.getByLabelText('Custom agent'), { target: { value: 'worker-x' } });

    fireEvent.click(screen.getByRole('button', { name: /Create Rule/i }));

    await waitFor(() => expect(onSave).toHaveBeenCalled());
    const rule = onSave.mock.calls[0][0];
    expect(rule.from).toEqual({ agent: 'worker-x' });
  });
});
