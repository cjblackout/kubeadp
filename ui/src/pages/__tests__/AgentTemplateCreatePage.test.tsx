import { describe, it, expect, vi, beforeEach } from 'vitest';
import { screen, fireEvent } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import ResourceFormPage from '../ResourceFormPage';
import { templatesKind } from '../kinds/templates';
const AgentTemplateCreatePage = () => <ResourceFormPage spec={templatesKind} mode="create" />;

// Mock TimeAgo to avoid timing issues
vi.mock('../../components/TimeAgo', () => ({
  default: ({ date }: { date: string }) => <span>{date}</span>,
}));

describe('AgentTemplateCreatePage', () => {
  beforeEach(() => {
    localStorage.clear();
    // Clear cookies
    document.cookie.split(';').forEach((c) => {
      document.cookie = c.trim().split('=')[0] + '=;expires=Thu, 01 Jan 1970 00:00:00 GMT;path=/';
    });
  });

  it('renders page title', () => {
    renderWithProviders(<AgentTemplateCreatePage />, { initialEntries: ['/templates/create'] });

    expect(screen.getByRole('heading', { name: 'New Template' })).toBeInTheDocument();
  });

  it('renders form fields', () => {
    renderWithProviders(<AgentTemplateCreatePage />, { initialEntries: ['/templates/create'] });

    expect(screen.getByLabelText(/^Name( \*)?$/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));
    expect(screen.getByLabelText('Workspace Directory')).toBeInTheDocument();
  });

  it('lists only engine display names without default wording', () => {
    renderWithProviders(<AgentTemplateCreatePage />, { initialEntries: ['/templates/create'] });

    fireEvent.click(screen.getByRole('button', { name: /Expand All/i }));
    const engineBtn = screen.getByRole('button', { name: 'Engine' });
    expect(engineBtn).toHaveTextContent('OpenCode');
    fireEvent.click(engineBtn);

    expect(screen.getByRole('option', { name: 'OpenCode' })).toBeInTheDocument();
    expect(screen.getByRole('option', { name: 'Antigravity' })).toBeInTheDocument();
    expect(screen.getByRole('option', { name: 'Claude Code' })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: /default/i })).not.toBeInTheDocument();
  });

  it('renders cancel and submit buttons', () => {
    renderWithProviders(<AgentTemplateCreatePage />, { initialEntries: ['/templates/create'] });

    const cancelButton = screen.getByRole('button', { name: 'Cancel' });
    expect(cancelButton).toBeInTheDocument();

    const submitButton = screen.getByRole('button', { name: 'Create' });
    expect(submitButton).toBeInTheDocument();
  });
});
