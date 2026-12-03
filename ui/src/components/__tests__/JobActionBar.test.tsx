import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ToastProvider } from '../../contexts/ToastContext';
import JobActionBar from '../JobActionBar';

function renderBar(workerStatus: string) {
  window.fetch = vi.fn(async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ToastProvider>
        <JobActionBar namespace="ns" name="j" isCompleted workerStatus={workerStatus} />
      </ToastProvider>
    </QueryClientProvider>,
  );
}

describe('JobActionBar retry', () => {
  it('requires a follow-up prompt for a job that finished successfully', () => {
    renderBar('done');
    fireEvent.click(screen.getByText('Retry'));
    const submit = screen.getByText('Submit') as HTMLButtonElement;
    expect(submit.disabled).toBe(true);
    expect(screen.getByText(/needs a follow-up prompt/i)).toBeTruthy();
    fireEvent.change(screen.getByPlaceholderText('Enter text...'), { target: { value: 'continue' } });
    expect(submit.disabled).toBe(false);
  });

  it('allows an empty retry for a failed job', () => {
    renderBar('failed');
    fireEvent.click(screen.getByText('Retry'));
    expect((screen.getByText('Submit') as HTMLButtonElement).disabled).toBe(false);
  });

  it('hides worker actions when unbound or lost', () => {
    window.fetch = vi.fn(async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;
    const { rerender } = render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    expect(screen.queryByText('Retry')).toBeNull();

    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="lost" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    // A lost job shows no error banner here (the lost explanation lives in the
    // Worker Job panel) and must not call any worker endpoint.
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByText(/Worker actions are unavailable/i)).toBeInTheDocument();
    expect(screen.queryByText('Retry')).toBeNull();
  });

  it('gates Pause and Resume by worker status', () => {
    window.fetch = vi.fn(async () => new Response('{}', { status: 200 })) as unknown as typeof fetch;
    const { rerender } = render(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="running" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByText('Pause')).toBeInTheDocument();
    expect(screen.queryByText('Resume')).toBeNull();

    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <ToastProvider>
          <JobActionBar namespace="ns" name="j" jobId="j1" workerStatus="paused" />
        </ToastProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByText('Resume')).toBeInTheDocument();
    expect(screen.queryByText('Pause')).toBeNull();
  });
});
