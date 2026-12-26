// Copyright Contributors to the kubeadp project

import { fireEvent, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { renderWithProviders } from '../../test/utils';
import SearchDialog, { rankHits } from '../SearchDialog';

const hit = (kind: string, name: string, namespace = 'default') => ({ kind, name, namespace, to: `/${name}` });

describe('SearchDialog', () => {
  it('opens with Ctrl+K and closes with Escape', async () => {
    renderWithProviders(<SearchDialog />);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const input = screen.getByRole('combobox', { name: 'Search all namespaces' });
    fireEvent.change(input, { target: { value: 'no-such-object' } });
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent('Nothing found.'));
    fireEvent.keyDown(input, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('ranks exact names first and matches every word', () => {
    const hits = [hit('Job', 'my-web'), hit('Agent', 'web-1'), hit('Agent', 'web'), hit('Team', 'ops', 'web-ns')];
    expect(rankHits(hits, 'web').map((h) => h.name)).toEqual(['web', 'web-1', 'my-web', 'ops']);
    expect(rankHits(hits, 'agent web-1').map((h) => h.name)).toEqual(['web-1']);
    expect(rankHits(hits, ' ')).toEqual([]);
  });
});
