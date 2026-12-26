import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import AgentTemplateForm from '../AgentTemplateForm';
import { ToastProvider } from '../../contexts/ToastContext';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import { AgentTemplate } from '../../api/client';
import { openAdvanced } from '../../test/forms';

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
  hosts: ['jobs'],
  engine: 'opencode',
  workspaceDir: '/workspace',
  maxConcurrentJobs: 3,
  credentialsCount: 0,
  pluginsCount: 0,
  createdAt: '2026-12-01T00:00:00Z',
  agentCount: 0,
  generation: 7,
  spec: {
    hosts: ['jobs'],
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
    renderWithProviders(
      <AgentTemplateForm mode="edit" initial={SAMPLE_TEMPLATE} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Expand All' }));
    openAdvanced();

    const type = (id: string, value: string) =>
      fireEvent.change(document.getElementById(id)!, { target: { value } });
    type('proxy-httpProxy', 'http://proxy:8080');
    type('quota-maxJobStarts', '10');
    type('quota-windowSeconds', '60');
    type('storage-sessions-size', '1Gi');
    type('worker-maxRuntime', '45');
    type('agent-config-json', '{"a": 1}');
    fireEvent.click(screen.getByRole('button', { name: '+ Add Port' }));
    type('extraport-name', 'metrics');
    type('extraport-port', '3000');
    fireEvent.click(screen.getByRole('button', { name: 'Add Port' }));
    type('imagePullSecrets', 'regcred');
    fireEvent.keyDown(document.getElementById('imagePullSecrets')!, { key: 'Enter' });

    fireEvent.click(await screen.findByRole('button', { name: /Changes \(/ }));
    const summary = await screen.findByTestId('agenttemplate-edit-changes-summary');
    for (const entry of [
      'Proxy › Http Proxy: not set → http://proxy:8080',
      'Quota › Max Job Starts: not set → 10',
      'Quota › Window Seconds: not set → 3600',
      'Persistence › Sessions › Size: not set → 1Gi',
      'Worker › Max Runtime: not set → 45m',
      'Config › A: not set → 1',
      'Extra Ports: not set → 1 entry',
      'Image Pull Secrets: not set → 1 entry',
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
    openAdvanced();
    fireEvent.change(screen.getByLabelText('Configuration'), { target: { value: '{' } });

    // The form survives the re-render.
    expect(screen.getByText('Edit base')).toBeInTheDocument();
    // No structured change is reported while the JSON is invalid.
    expect(
      screen.queryByRole('button', { name: /Changes \(/ }),
    ).not.toBeInTheDocument();

    // Submitting surfaces the field error instead of an uncaught exception.
    fireEvent.click(screen.getByRole('button', { name: 'Save Changes' }));
    await waitFor(() =>
      expect(screen.getByText('Configuration must be valid JSON.')).toBeInTheDocument(),
    );
    expect(screen.getByText('Edit base')).toBeInTheDocument();
  });
});
