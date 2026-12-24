import { describe, it, expect, vi } from 'vitest';
import { renderHook, act } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { fetchAllPages, useListAll, LIST_PAGE_SIZE } from '../useListAll';

function wrapper({ children }: { children: React.ReactNode }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
}

// A fake server that clamps the limit to 100 like the real API does.
function clampedServer(count: number) {
  const values = Array.from({ length: count }, (_, i) => `item-${i}`);
  const offsets: number[] = [];
  const fetchPage = async (offset: number) => {
    offsets.push(offset);
    return { items: values.slice(offset, offset + LIST_PAGE_SIZE), total: count };
  };
  return { values, offsets, fetchPage };
}

describe('fetchAllPages', () => {
  it('pages until the server total is reached, in order', async () => {
    const { values, offsets, fetchPage } = clampedServer(250);
    const all = await fetchAllPages(fetchPage);
    expect(all).toEqual(values);
    expect(offsets).toEqual([0, 100, 200]);
  });

  it('stops after one call when the list is empty', async () => {
    const { offsets, fetchPage } = clampedServer(0);
    const all = await fetchAllPages(fetchPage);
    expect(all).toEqual([]);
    expect(offsets).toEqual([0]);
  });

  it('stops when the last page is shorter than the limit', async () => {
    const { values, offsets, fetchPage } = clampedServer(150);
    const all = await fetchAllPages(fetchPage);
    expect(all).toEqual(values);
    expect(offsets).toEqual([0, 100]);
  });

  it('trusts the delivered page when the server omits the total', async () => {
    const fetchPage = async () => {
      return { items: ['a', 'b'], total: undefined as unknown as number };
    };
    const all = await fetchAllPages(fetchPage);
    expect(all).toEqual(['a', 'b']);
  });

  it('bounds the walk when the server keeps reporting a growing total', async () => {
    let calls = 0;
    const fetchPage = async (offset: number) => {
      calls += 1;
      return { items: new Array(LIST_PAGE_SIZE).fill('x'), total: offset + 10_000_000 };
    };
    const all = await fetchAllPages(fetchPage);
    // The guard is checked after each fetch, so the page at the bound is
    // fetched once and then the walk stops.
    expect(calls).toBe(1001);
    expect(all.length).toBe(100_100);
  });
});

describe('useListAll', () => {
  it('resolves to the full item array and uses the given query key', async () => {
    const { values, fetchPage } = clampedServer(250);
    const { result } = renderHook(
      () => useListAll(['my-list'], fetchPage),
      { wrapper },
    );
    await vi.waitFor(() => expect(result.current.data).toEqual(values));
  });

  it('refetches through the latest fetchPage', async () => {
    const a = clampedServer(120);
    const b = clampedServer(2);
    const { result, rerender } = renderHook(
      ({ page }: { page: (offset: number) => Promise<{ items: string[]; total: number }> }) =>
        useListAll(['refetch-test'], page),
      { wrapper, initialProps: { page: a.fetchPage } },
    );
    await vi.waitFor(() => expect(result.current.data).toEqual(a.values));

    rerender({ page: b.fetchPage });
    await act(async () => {
      await result.current.refetch();
    });
    // The refetch promise resolves before React flushes the observer's
    // re-render, so poll for the new data instead of asserting immediately.
    await vi.waitFor(() => expect(result.current.data).toEqual(b.values));
    expect(a.offsets).toEqual([0, 100]);
    expect(b.offsets).toEqual([0]);
  });
});
