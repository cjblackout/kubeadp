import { act, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import ConnectionBanner from '../ConnectionBanner';
import { installAuthFetch } from '../../auth';

const original = window.fetch;
afterEach(() => {
  window.fetch = original;
});

it('names a lost connection after the second failed request, until the next answer', async () => {
  const server = vi.fn().mockRejectedValue(new TypeError('Failed to fetch'));
  window.fetch = server;
  installAuthFetch();
  render(<ConnectionBanner />);
  const ask = () => act(async () => void (await window.fetch('/api/v1/jobs').catch(() => undefined)));

  await ask();
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  await ask();
  expect(screen.getByRole('alert')).toHaveTextContent('Connection Lost');
  server.mockResolvedValue(new Response('{}'));
  await ask();
  expect(screen.queryByRole('alert')).not.toBeInTheDocument();
});
