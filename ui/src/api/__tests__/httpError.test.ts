import { describe, it, expect, vi, afterEach } from 'vitest';
import { api } from '../client';

afterEach(() => vi.restoreAllMocks());

describe('error messages of failed requests', () => {
  it('uses the plain-text body of an authorization refusal', async () => {
    window.fetch = vi.fn(async () =>
      new Response('Forbidden: missing permission list on jobs (kubeopencode.io)', { status: 403 }),
    ) as unknown as typeof fetch;
    await expect(api.getNamespaces()).rejects.toMatchObject({
      message: 'Forbidden: missing permission list on jobs (kubeopencode.io)',
      status: 403,
    });
  });

  it('prefers the message of a JSON error', async () => {
    window.fetch = vi.fn(async () =>
      new Response(JSON.stringify({ error: 'E', message: 'worker said no' }), { status: 400 }),
    ) as unknown as typeof fetch;
    await expect(api.getNamespaces()).rejects.toMatchObject({ message: 'worker said no', status: 400 });
  });

  it('falls back to the status for an empty body', async () => {
    window.fetch = vi.fn(async () => new Response('', { status: 502 })) as unknown as typeof fetch;
    await expect(api.getNamespaces()).rejects.toMatchObject({ message: 'HTTP 502' });
  });
});
