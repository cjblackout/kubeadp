import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import api from '../../api/client';
import { StorageSection, type StorageSectionProps } from '../StorageSection';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    default: {
      ...actual.default,
      listStorageClasses: vi.fn(),
    },
  };
});

function renderStorage(overrides: Partial<StorageSectionProps> = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const props: StorageSectionProps = {
    namespace: 'default',
    sessionsSize: '1Gi',
    onSessionsSizeChange: vi.fn(),
    sessionsDeletionPolicy: 'Delete',
    onSessionsDeletionPolicyChange: vi.fn(),
    sessionsStorageClass: '',
    onSessionsStorageClassChange: vi.fn(),
    workspaceSize: '10Gi',
    onWorkspaceSizeChange: vi.fn(),
    workspaceDeletionPolicy: 'Retain',
    onWorkspaceDeletionPolicyChange: vi.fn(),
    workspaceStorageClass: '',
    onWorkspaceStorageClassChange: vi.fn(),
    ...overrides,
  };
  return {
    props,
    ...render(
      <QueryClientProvider client={qc}>
        <StorageSection {...props} />
      </QueryClientProvider>,
    ),
  };
}

describe('StorageSection', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders Sessions and Workspace blocks with Cluster Default (<name>) and Delete/Retain options', async () => {
    vi.mocked(api.listStorageClasses).mockResolvedValue({
      items: [
        { name: 'standard', provisioner: 'rancher.io/local-path', default: true },
        { name: 'fast-ssd', provisioner: 'csi.example.io/ssd', default: false },
      ],
    });

    renderStorage();

    expect(screen.getByRole('heading', { name: 'Sessions' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Workspace' })).toBeInTheDocument();

    await waitFor(() => {
      const btn = document.getElementById('storage-sessions-class');
      expect(btn?.textContent).toContain('Cluster Default (standard)');
    });

    // Deletion Policy has Delete and Retain only (no Default option)
    const policyBtn = document.getElementById('storage-sessions-deletion-policy')!;
    fireEvent.click(policyBtn);
    expect(screen.getByRole('option', { name: 'Delete' })).toBeInTheDocument();
    expect(screen.getByRole('option', { name: 'Retain' })).toBeInTheDocument();
    expect(screen.queryByRole('option', { name: 'Default' })).not.toBeInTheDocument();
  });

  it('keeps a missing stored storage class selected with the Not Found badge', async () => {
    vi.mocked(api.listStorageClasses).mockResolvedValue({
      items: [{ name: 'standard', provisioner: 'rancher.io/local-path', default: true }],
    });

    renderStorage({ workspaceStorageClass: 'legacy-sc' });

    await waitFor(() => {
      expect(screen.getByText('Not Found')).toBeInTheDocument();
    });
    const btn = document.getElementById('storage-workspace-class');
    expect(btn?.textContent).toContain('legacy-sc');
  });

  it('falls back to a text input with the error when storage classes cannot be loaded', async () => {
    vi.mocked(api.listStorageClasses).mockRejectedValue(new Error('forbidden'));

    renderStorage({ sessionsStorageClass: 'manual-sc' });

    await waitFor(() => {
      expect(screen.getAllByText(/Could not load storage classes: forbidden/).length).toBe(2);
    });
    const input = document.getElementById('storage-sessions-class') as HTMLInputElement;
    expect(input.tagName).toBe('INPUT');
    expect(input.value).toBe('manual-sc');
  });

  it('makes Size and Storage Class read-only when volumes already exist while keeping Deletion Policy editable', async () => {
    vi.mocked(api.listStorageClasses).mockResolvedValue({
      items: [{ name: 'standard', provisioner: 'rancher.io/local-path', default: true }],
    });

    renderStorage({ volumesExist: true });

    await waitFor(() => {
      expect(document.getElementById('storage-sessions-class')).toBeDisabled();
    });
    expect(document.getElementById('storage-sessions-size')).toBeDisabled();
    expect(document.getElementById('storage-workspace-size')).toBeDisabled();
    expect(document.getElementById('storage-workspace-class')).toBeDisabled();
    expect(document.getElementById('storage-sessions-deletion-policy')).not.toBeDisabled();
    expect(document.getElementById('storage-workspace-deletion-policy')).not.toBeDisabled();
  });
});
