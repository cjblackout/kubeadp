import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import ConfigForm from '../ConfigForm';
import { ToastProvider } from '../../contexts/ToastContext';
import api, { ConfigResponse } from '../../api/client';

vi.mock('../../api/client', async () => {
  const actual = await vi.importActual<typeof import('../../api/client')>('../../api/client');
  return {
    ...actual,
    default: {
      ...actual.default,
      getSchema: vi.fn().mockResolvedValue({}),
      patchConfig: vi.fn(),
    },
  };
});

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>{ui}</ToastProvider>
    </QueryClientProvider>,
  );
}

// A cluster config with every form-visible field set, exactly as the server returns it
// in `rawSpec` (the stored KubeadpConfig spec).
const STORED_SPEC: Record<string, unknown> = {
  clusterDomain: 'example.com',
  systemImage: { image: 'ghcr.io/cjblackout/kubeadp:v1', imagePullPolicy: 'IfNotPresent' },
  cleanup: { ttlSecondsAfterFinished: 3600, maxRetainedJobs: 50 },
  proxy: { httpProxy: 'http://http-proxy:3128', httpsProxy: 'https://https-proxy:3129', noProxy: 'localhost' },
  observability: {
    openTelemetry: {
      enabled: true,
      endpoint: 'http://otel:4318',
      headers: {
        'x-trace': { value: 'abc' },
        'x-secret': { valueFrom: { secretKeyRef: { name: 'trace-secret', key: 'hdr', optional: true } } },
      },
      enableLLMTraces: true,
      recordContent: false,
      resourceAttributes: { service: 'kubeadp' },
    },
  },
  agentDefaults: {
    engine: 'antigravity',
    workspaceDir: '/workspace',
    caBundle: {
      configMapRef: { name: 'ca-cm', key: 'tls' },
      secretRef: { name: 'ca-secret', key: 'ca', optional: true },
    },
    imagePullSecrets: [{ name: 'reg-pull' }],
  },
  workerDefaults: {
    gcMaxAgeDays: 30,
    stallMinutes: 5,
    launchTimeoutSecs: 120,
    shutdownGraceSecs: 60,
    defaultEffort: 'high',
    maxRuntime: '2h',
    stallPolicy: { enabled: true, threshold: '20m', maxRetries: 3, backoff: '1m', backoffMax: '10m' },
    proxy: {
      http: { value: 'http://wd-proxy:3128' },
      https: { valueFrom: { secretKeyRef: { name: 'wd-proxy-secret', key: 'https', optional: true } } },
      noProxy: { value: '10.0.0.0/8' },
    },
    hindsight: {
      enabled: true,
      bank: 'team-bank',
      tag: 'tag-1',
      url: 'http://hindsight',
      profile: 'p1',
      autoRecall: true,
      autoRetain: false,
      turnSync: true,
      apiKeySecretRef: { name: 'api-key', key: 'k', optional: true },
    },
    a2a: {
      enabled: true,
      interruptMinSecs: 30,
      liveStdin: true,
      liveIdleSecs: 10,
      mcpEnabled: false,
      ackSecs: 5,
      forceSecs: 2,
      echo: true,
      inboxTtlSecs: 600,
    },
  },
  jobDefaults: {
    effort: 'low',
    sandbox: true,
    hindsight: { enabled: true, query: 'recall', turnSync: false },
    proxy: 'http://job-proxy',
  },
  a2a: { audit: { enabled: true } },
};

const SAMPLE_CONFIG: ConfigResponse = {
  name: 'cluster',
  createdAt: '2026-01-01T00:00:00Z',
  generation: 3,
  rawSpec: STORED_SPEC,
};

describe('Config round-trip (stored spec -> form -> patch)', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.clearAllMocks();
  });

  it('round-trips an unchanged config to an empty spec patch', async () => {
    vi.mocked(api.patchConfig).mockResolvedValue(SAMPLE_CONFIG);
    renderWithProviders(<ConfigForm initial={SAMPLE_CONFIG} onSuccess={vi.fn()} onCancel={vi.fn()} />);

    // The form renders synchronously; give it a tick for the patch memo.
    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchConfig).toHaveBeenCalledWith(expect.objectContaining({ generation: 3, spec: {} }));
    });
  });

  it('shows the cleanup at once and counts what is set in the folded sections', () => {
    renderWithProviders(<ConfigForm initial={SAMPLE_CONFIG} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    expect(screen.getByLabelText('Delete Finished Jobs After')).toHaveValue(1);
    expect(screen.queryByLabelText('Cluster Domain')).not.toBeInTheDocument();
    expect(document.getElementById('section-system')).toHaveTextContent('3 Set');
  });

  it('asks for the collector when telemetry is switched on', () => {
    renderWithProviders(
      <ConfigForm
        initial={{ ...SAMPLE_CONFIG, rawSpec: { observability: { openTelemetry: { enabled: true } } } }}
        onSuccess={vi.fn()}
        onCancel={vi.fn()}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));
    expect(screen.getByText('Collector is required while telemetry is on.')).toBeInTheDocument();
    expect(api.patchConfig).not.toHaveBeenCalled();
  });

  it('offers the default engine of the agents', async () => {
    vi.mocked(api.patchConfig).mockResolvedValue(SAMPLE_CONFIG);
    const { container } = renderWithProviders(<ConfigForm initial={SAMPLE_CONFIG} onSuccess={vi.fn()} onCancel={vi.fn()} />);
    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    const engine = container.querySelector('#agentDefaults-engine') as HTMLElement;
    expect(engine).toHaveTextContent('Antigravity');
    fireEvent.click(engine);
    fireEvent.click(screen.getByRole('option', { name: 'Claude Code' }));
    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));
    await waitFor(() => {
      expect(api.patchConfig).toHaveBeenCalledWith(
        expect.objectContaining({ spec: { agentDefaults: { engine: 'claude-code' } } }),
      );
    });
  });

  it('patches only the changed field when the cluster domain changes', async () => {
    vi.mocked(api.patchConfig).mockResolvedValue(SAMPLE_CONFIG);
    renderWithProviders(<ConfigForm initial={SAMPLE_CONFIG} onSuccess={vi.fn()} onCancel={vi.fn()} />);

    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    const domain = screen.getByLabelText(/Cluster Domain/i);
    fireEvent.change(domain, { target: { value: 'other.local' } });

    fireEvent.click(screen.getByRole('button', { name: /Save Changes/i }));

    await waitFor(() => {
      expect(api.patchConfig).toHaveBeenCalledWith(expect.objectContaining({ generation: 3, spec: { clusterDomain: 'other.local' } }));
    });
  });
});
