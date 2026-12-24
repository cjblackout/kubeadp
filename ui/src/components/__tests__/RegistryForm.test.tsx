import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { MemoryRouter } from 'react-router-dom';
import RegistryForm from '../RegistryForm';
import { ToastProvider } from '../../contexts/ToastContext';
import { NamespaceProvider } from '../../contexts/NamespaceContext';
import api, { Registry } from '../../api/client';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    default: {
      ...actual.default,
      getNamespaces: vi.fn().mockResolvedValue({ namespaces: ['default'], all: false }),
      createRegistry: vi.fn(),
      patchRegistry: vi.fn(),
    },
  };
});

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

// A Registry with every spec field set, as the server returns it. `rawSpec` is
// the stored RegistrySpec that the form seeds from and PATCHes against.
const STORED_RAW_SPEC = {
  checkInterval: '10m',
  npmRegistryURL: 'https://npm.company.com/',
  images: [
    {
      name: 'go-dev',
      image: 'ghcr.io/example/kubeadp-agent:latest',
      secretRef: { name: 'reg-creds' },
      metadata: {
        description: 'Go toolchain',
        category: 'backend',
        tags: ['golang', 'backend'],
        tools: ['go', 'gopls'],
        baseImage: 'ubuntu:24.04',
        maintainer: 'team@company.com',
      },
    },
  ],
  skills: [
    {
      name: 'team-skills',
      git: {
        repository: 'https://example.org/org/skills.git',
        ref: 'main',
        path: 'skills/',
        names: ['frontend-design'],
        depth: 1,
        recurseSubmodules: true,
        secretRef: { name: 'git-creds' },
      },
      metadata: {
        description: 'Team skills',
        tags: ['design'],
        requiredCredentials: [{ env: 'API_TOKEN', description: 'The token' }],
      },
    },
  ],
  plugins: [
    {
      name: 'safety-net',
      plugin: { name: 'cc-safety-net', target: 'server', options: { verbose: true } },
      metadata: {
        description: 'Safety plugin',
        tags: ['safety'],
        requiredCredentials: [{ env: 'ENDPOINT' }],
      },
    },
  ],
};

const SAMPLE_REGISTRY: Registry = {
  name: 'catalog',
  namespace: 'default',
  summary: { images: 1, skills: 1, plugins: 1, readyCount: 1, totalCount: 3 },
  createdAt: '2026-12-01T00:00:00Z',
  generation: 4,
  rawSpec: STORED_RAW_SPEC,
  images: [{ name: 'go-dev', image: 'ghcr.io/example/kubeadp-agent:latest', phase: 'Ready' }],
  skills: [{ name: 'team-skills', repository: 'https://example.org/org/skills.git', ref: 'main', phase: 'Ready' }],
  plugins: [{ name: 'safety-net', package: 'cc-safety-net', target: 'server', phase: 'Ready' }],
};

describe('Registry round-trip (stored spec -> form -> patch)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
  });

  it('round-trips an unchanged Registry to an empty spec patch', async () => {
    vi.mocked(api.patchRegistry).mockResolvedValue(SAMPLE_REGISTRY);
    const onSuccess = vi.fn();
    renderWithProviders(
      <RegistryForm mode="edit" initial={SAMPLE_REGISTRY} onSuccess={onSuccess} onCancel={vi.fn()} />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchRegistry).toHaveBeenCalledWith(
        'default',
        'catalog',
        expect.objectContaining({ generation: 4, spec: {} }),
      );
    });
    expect(api.createRegistry).not.toHaveBeenCalled();
  });

  it('marks the form dirty when a field of an existing image row changes', () => {
    renderWithProviders(
      <RegistryForm mode="edit" initial={SAMPLE_REGISTRY} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );

    // The Images section is collapsed by default; open it so the row is mounted.
    const sectionButtons = screen.getAllByRole('button', { name: /Images/i });
    fireEvent.click(sectionButtons.find((b) => b.getAttribute('aria-expanded') !== null) ?? sectionButtons[0]);

    // No pending change before any edit.
    expect(screen.queryByText('Unsaved changes')).toBeNull();

    // Change the tag of the stored image: same row count, different content, so a
    // length-only comparison of the stored and built lists would miss it.
    const imageRef = screen.getByDisplayValue('ghcr.io/example/kubeadp-agent:latest');
    fireEvent.change(imageRef, { target: { value: 'ghcr.io/example/kubeadp-agent:v2' } });

    expect(screen.getByText('Unsaved changes')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Changes (1)' })).toBeTruthy();
  });

  it('patches only the changed field when the check interval changes', async () => {
    vi.mocked(api.patchRegistry).mockResolvedValue(SAMPLE_REGISTRY);
    renderWithProviders(
      <RegistryForm mode="edit" initial={SAMPLE_REGISTRY} onSuccess={vi.fn()} onCancel={vi.fn()} />,
    );

    // The Catalog Settings section is collapsed by default; open it so its input
    // is mounted. The section header is the button carrying aria-expanded.
    const sectionButtons = screen.getAllByRole('button', { name: /Catalog Settings/i });
    fireEvent.click(sectionButtons.find((b) => b.getAttribute('aria-expanded') !== null) ?? sectionButtons[0]);
    const checkInput = screen.getByPlaceholderText('10m');
    fireEvent.change(checkInput, { target: { value: '5m' } });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchRegistry).toHaveBeenCalledWith(
        'default',
        'catalog',
        expect.objectContaining({ generation: 4, spec: { checkInterval: '5m' } }),
      );
    });
  });
});
