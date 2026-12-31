import { describe, it, expect, beforeEach } from 'vitest';
import { screen, fireEvent, waitFor } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import ResourceFormPage from '../ResourceFormPage';
import { teamsKind } from '../kinds/teams';
const TeamCreatePage = () => <ResourceFormPage spec={teamsKind} mode="create" />;

function setNs(ns: string) {
  document.cookie = `kubeadp_namespace=${encodeURIComponent(ns)};path=/`;
}

describe('TeamCreatePage', () => {
  beforeEach(() => {
    // Clear cookies
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title', () => {
    renderWithProviders(<TeamCreatePage />, { initialEntries: ['/teams/create'] });

    expect(screen.getByRole('heading', { name: 'New Team' })).toBeInTheDocument();
  });

  it('renders form fields', () => {
    renderWithProviders(<TeamCreatePage />, { initialEntries: ['/teams/create'] });

    expect(screen.getByLabelText(/^Name\s*\*?$/)).toBeInTheDocument();
    expect(screen.getByText('Display Name')).toBeInTheDocument();
    expect(screen.getByText('Description')).toBeInTheDocument();
  });

  it('shows the namespace placeholder when All Namespaces is active', async () => {
    renderWithProviders(<TeamCreatePage />, { initialEntries: ['/teams/create'] });

    const nsButton = await screen.findByLabelText(/^Namespace$/i);
    expect(nsButton).toHaveTextContent('default');
  });

  it('hides the namespace dropdown when a single namespace is chosen', async () => {
    setNs('default');
    renderWithProviders(<TeamCreatePage />, { initialEntries: ['/teams/create'] });

    await screen.findByLabelText(/^Name\s*\*?$/);
    await waitFor(() => {
      expect(screen.queryByLabelText(/^Namespace$/i)).not.toBeInTheDocument();
    });
  });

  it('sanitizes the name input to a kubernetes-style name', () => {
    renderWithProviders(<TeamCreatePage />, { initialEntries: ['/teams/create'] });

    const nameInput = screen.getByLabelText(/^Name\s*\*?$/);
    fireEvent.change(nameInput, { target: { value: 'My New Team!' } });
    expect(nameInput).toHaveValue('my-new-team!');
    expect(screen.getByText('Lowercase letters, digits and hyphens only.')).toBeInTheDocument();
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<TeamCreatePage />, { initialEntries: ['/teams/create'] });

    const cancelButton = screen.getByRole('button', { name: 'Cancel' });
    expect(cancelButton).toBeInTheDocument();

    const submitButton = screen.getByRole('button', { name: 'Create' });
    expect(submitButton).toBeInTheDocument();
  });
});
