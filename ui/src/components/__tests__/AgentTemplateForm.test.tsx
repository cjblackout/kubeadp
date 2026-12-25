import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import AgentTemplateForm from '../AgentTemplateForm';
import { ToastProvider } from '../../contexts/ToastContext';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import { AgentTemplate } from '../../api/client';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    default: {
      ...actual.default,
      listTeams: vi.fn().mockResolvedValue({ teams: [{ group: 'default' }], total: 1 }),
      getNamespaces: vi.fn().mockResolvedValue({ namespaces: ['default'] }),
      getSchema: vi.fn().mockResolvedValue(undefined),
      patchAgentTemplate: vi.fn(),
    },
  };
});

const SAMPLE_TEMPLATE: AgentTemplate = {
  name: 'base',
  namespace: 'default',
  teamRef: { name: 'default' },
  role: 'worker',
  engine: 'opencode',
  workspaceDir: '/workspace',
  maxConcurrentJobs: 3,
  contextsCount: 0,
  credentialsCount: 0,
  skillsCount: 0,
  pluginsCount: 0,
  createdAt: '2026-12-01T00:00:00Z',
  agentCount: 0,
  generation: 7,
  spec: {
    role: 'worker',
    engine: 'opencode',
    teamRef: { name: 'default' },
    workspaceDir: '/workspace',
    maxConcurrentJobs: 3,
  },
};

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>
        <NamespaceProvider>
          <ToastProvider>{ui}</ToastProvider>
        </NamespaceProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe('AgentTemplateForm (edit mode)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
  });

  it('shows no pending changes or unsaved-changes marker before any edit', () => {
    renderWithProviders(
      <AgentTemplateForm mode="edit" initial={SAMPLE_TEMPLATE} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    expect(screen.getByText('Edit base')).toBeInTheDocument();
    expect(screen.queryByText('Unsaved changes')).not.toBeInTheDocument();
    expect(
      screen.queryByRole('button', { name: /Changes \(/ }),
    ).not.toBeInTheDocument();
  });

  it('lists a pending change for each edited field group', async () => {
    const { container } = renderWithProviders(
      <AgentTemplateForm mode="edit" initial={SAMPLE_TEMPLATE} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Expand All' }));

    // Proxy (the id distinguishes it from the advanced worker proxy field)
    fireEvent.change(container.querySelector<HTMLInputElement>('#agent-http-proxy')!, {
      target: { value: 'http://proxy:8080' },
    });
    // Quota
    fireEvent.change(screen.getByLabelText('Max Job Starts'), { target: { value: '10' } });
    fireEvent.change(screen.getByLabelText('Window Seconds'), { target: { value: '3600' } });
    // Storage
    fireEvent.change(document.getElementById('storage-sessions-size')!, { target: { value: '1Gi' } });
    // Web terminal
    fireEvent.click(screen.getByLabelText('Enable Web Terminal'));
    // CA bundle
    fireEvent.change(screen.getByPlaceholderText('Name of the ConfigMap or Secret'), {
      target: { value: 'ca-bundle' },
    });
    // Inline config
    fireEvent.change(screen.getByLabelText('Inline Config'), { target: { value: '{"a": 1}' } });
    // Extra port
    fireEvent.click(screen.getByRole('button', { name: '+ Add Port' }));
    fireEvent.change(container.querySelector<HTMLInputElement>('#extraport-name')!, {
      target: { value: 'metrics' },
    });
    fireEvent.change(screen.getByPlaceholderText('3000'), { target: { value: '3000' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add port' }));
    // Image pull secret
    const secretInput = screen.getByPlaceholderText(
      'Secret name for pulling the container image...',
    );
    fireEvent.change(secretInput, { target: { value: 'regcred' } });
    fireEvent.keyDown(secretInput, { key: 'Enter' });
    // Worker default model
    fireEvent.change(screen.getByLabelText('Default Model'), { target: { value: 'model-x' } });

    fireEvent.click(await screen.findByRole('button', { name: /Changes \(/ }));
    const summary = await screen.findByTestId('agenttemplate-edit-changes-summary');
    for (const entry of [
      'worker settings changed',
      'storage changed',
      'quota changed',
      'extra ports changed',
      'proxy changed',
      'CA bundle changed',
      'image pull secrets changed',
      'web terminal changed',
      'inline config changed',
    ]) {
      expect(summary, entry).toHaveTextContent(entry);
    }
    expect(screen.getByText('Unsaved changes')).toBeInTheDocument();
  });

  it('does not crash when the inline config is invalid JSON', async () => {
    renderWithProviders(
      <AgentTemplateForm mode="edit" initial={SAMPLE_TEMPLATE} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Expand All' }));
    fireEvent.change(screen.getByLabelText('Inline Config'), { target: { value: '{' } });

    // The form survives the re-render.
    expect(screen.getByText('Edit base')).toBeInTheDocument();
    // No structured change is reported while the JSON is invalid.
    expect(
      screen.queryByRole('button', { name: /Changes \(/ }),
    ).not.toBeInTheDocument();

    // Submitting surfaces the field error instead of an uncaught exception.
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }));
    await waitFor(() =>
      expect(screen.getAllByText('Inline config must be valid JSON.').length).toBeGreaterThan(0),
    );
    expect(screen.getByText('Edit base')).toBeInTheDocument();
  });

  it('shows an error for invalid plugin options instead of accepting them', async () => {
    renderWithProviders(
      <AgentTemplateForm mode="edit" initial={SAMPLE_TEMPLATE} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Expand All' }));
    fireEvent.click(screen.getByRole('button', { name: '+ Add Plugin' }));

    fireEvent.change(screen.getByLabelText('Package'), { target: { value: 'some-plugin' } });
    fireEvent.change(screen.getByLabelText('Options (JSON)'), { target: { value: '{' } });
    expect(screen.getByText('Options must be valid JSON.')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Add plugin' })).toBeDisabled();

    fireEvent.change(screen.getByLabelText('Options (JSON)'), {
      target: { value: '{"flag": true}' },
    });
    await waitFor(() => expect(screen.getByRole('button', { name: 'Add plugin' })).not.toBeDisabled());
  });

  it('shows an MCP servers change in the pending changes', async () => {
    renderWithProviders(
      <AgentTemplateForm mode="edit" initial={SAMPLE_TEMPLATE} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Expand All' }));
    fireEvent.click(screen.getByRole('button', { name: '+ Add MCP Server' }));

    fireEvent.change(screen.getByPlaceholderText('my-server'), { target: { value: 'ctx' } });
    fireEvent.change(screen.getByPlaceholderText('npm package specifier'), {
      target: { value: '@acme/ctx' },
    });
    await waitFor(() => expect(screen.getByRole('button', { name: 'Add mcp server' })).not.toBeDisabled());
    fireEvent.click(screen.getByRole('button', { name: 'Add mcp server' }));

    const changes = await screen.findByRole('button', { name: /Changes \(1\)/ });
    fireEvent.click(changes);
    expect(screen.getByTestId('agenttemplate-edit-changes-summary')).toHaveTextContent(
      'MCP servers changed',
    );
  });
});
