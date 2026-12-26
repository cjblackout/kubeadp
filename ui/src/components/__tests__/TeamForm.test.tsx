import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import api from '../../api/client';
import TeamForm from '../TeamForm';

describe('TeamForm', () => {
  beforeEach(() => vi.restoreAllMocks());

  it('creates a team; the name follows the display name until it is changed', async () => {
    const create = vi.spyOn(api, 'createTeam').mockResolvedValue({});
    renderWithProviders(<TeamForm mode="create" namespace="default" onSuccess={vi.fn()} onCancel={vi.fn()} />);
    const display = screen.getByLabelText('Display Name');
    fireEvent.change(display, { target: { value: 'Platform Team' } });
    expect(screen.getByLabelText(/^Name( \*)?$/)).toHaveValue('platform-team');
    fireEvent.change(screen.getByLabelText(/^Name( \*)?$/), { target: { value: 'platform' } });
    fireEvent.change(display, { target: { value: 'Platform and Tools' } });
    fireEvent.click(screen.getByLabelText(/Messaging Between Members/));
    fireEvent.click(screen.getByRole('button', { name: 'Create' }));
    await waitFor(() =>
      expect(create).toHaveBeenCalledWith('default', {
        name: 'platform',
        displayName: 'Platform and Tools',
        description: undefined,
        a2a: { enabled: false },
      }),
    );
  });
});
