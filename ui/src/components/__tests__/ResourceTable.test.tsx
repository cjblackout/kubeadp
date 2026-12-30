import React from 'react';
import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { ApiError } from '../../api/client';
import ResourceTable, { ResourceColumn } from '../ResourceTable';

interface Item {
  id: string;
  name: string;
  state: string;
  count: number;
}

const ITEMS: Item[] = [
  { id: '1', name: 'beta', state: 'Ready', count: 5 },
  { id: '2', name: 'alpha', state: 'Pending', count: 12 },
];

const COLUMNS: ResourceColumn<Item>[] = [
  {
    key: 'name',
    label: 'Name',
    mobileRole: 'name',
    sortValue: (i) => i.name,
    render: (i) => <span>{i.name}</span>,
  },
  {
    key: 'state',
    label: 'State',
    mobileRole: 'state',
    sortValue: (i) => i.state,
    render: (i) => <span>{i.state}</span>,
  },
  {
    key: 'count',
    label: 'Count',
    mobileLabel: 'Count',
    sortValue: (i) => i.count,
    render: (i) => <span>{i.count}</span>,
  },
];

function renderTable(props: Partial<React.ComponentProps<typeof ResourceTable<Item>>> = {}) {
  return render(
    <MemoryRouter>
      <ResourceTable
        rows={ITEMS}
        columns={COLUMNS}
        getRowKey={(i) => i.id}
        emptyState={<div>Nothing here</div>}
        ariaLabel="Items"
        {...props}
      />
    </MemoryRouter>
  );
}

describe('ResourceTable', () => {
  it('renders rows in desktop table and mobile list', () => {
    renderTable();
    expect(screen.getByRole('table', { name: 'Items' })).toBeInTheDocument();
    expect(screen.getAllByText('alpha').length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText('beta').length).toBeGreaterThanOrEqual(1);
  });

  it('shows the values of a table row as chips without the label of the column header', () => {
    renderTable();
    expect(screen.getAllByTestId('fact-count').map((n) => n.textContent)).toEqual(ITEMS.map((i) => String(i.count)));
    expect(screen.queryByTestId('fact-name')).toBeNull();
    expect(screen.queryByTestId('fact-state')).toBeNull();
  });

  it('labels the values of a phone row with chips', () => {
    vi.stubGlobal('matchMedia', () => ({ matches: true, addEventListener: vi.fn(), removeEventListener: vi.fn() }));
    renderTable();
    vi.unstubAllGlobals();
    expect(screen.queryByRole('table')).toBeNull();
    expect(screen.getAllByTestId('fact-count')).toHaveLength(ITEMS.length);
  });

  it('sorts rows by numeric and string columns', () => {
    const { rerender } = renderTable({ sortKey: 'name', sortOrder: 'asc', onSort: vi.fn() });
    const rowsAsc = screen.getByRole('table').querySelectorAll('tbody tr');
    expect(rowsAsc[0]).toHaveTextContent('alpha');
    expect(rowsAsc[1]).toHaveTextContent('beta');

    rerender(
      <MemoryRouter>
        <ResourceTable
          rows={ITEMS}
          columns={COLUMNS}
          getRowKey={(i) => i.id}
          emptyState={<div>Nothing here</div>}
          ariaLabel="Items"
          sortKey="count"
          sortOrder="desc"
          onSort={vi.fn()}
        />
      </MemoryRouter>
    );
    const rowsDesc = screen.getByRole('table').querySelectorAll('tbody tr');
    expect(rowsDesc[0]).toHaveTextContent('alpha');
    expect(rowsDesc[1]).toHaveTextContent('beta');
  });

  it('calls onSort when sortable header button is clicked', () => {
    const onSort = vi.fn();
    renderTable({ sortKey: 'name', sortOrder: 'asc', onSort });
    const nameHeader = screen.getByRole('button', { name: 'Name' });
    fireEvent.click(nameHeader);
    expect(onSort).toHaveBeenCalledWith('name');
  });

  it('asks for a namespace when the list is refused', () => {
    renderTable({ error: new ApiError(403, 'Forbidden') });
    expect(screen.getByText('Select a namespace your account has access to.')).toBeInTheDocument();
  });

  it('renders error state with retry button', () => {
    const onRetry = vi.fn();
    renderTable({ error: new Error('boom'), errorTitle: 'Failed', onRetry });
    expect(screen.getByText(/Failed: boom/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it('renders empty state when rows are empty', () => {
    renderTable({ rows: [] });
    expect(screen.getByText('Nothing here')).toBeInTheDocument();
  });

  it('renders row actions', () => {
    renderTable({
      rowActions: (item) => <button type="button">Edit {item.name}</button>,
    });
    expect(screen.getAllByRole('button', { name: 'Edit alpha' }).length).toBeGreaterThanOrEqual(1);
  });

  it('expands a row with renderExpanded and keyboard support', () => {
    renderTable({
      rows: [ITEMS[0]],
      renderExpanded: (item) => <div data-testid="expanded">{item.name}-detail</div>,
    });
    const toggle = screen.getByRole('button', { name: 'Expand row' });
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(toggle);
    expect(screen.getByTestId('expanded')).toBeInTheDocument();
    const collapse = screen.getByRole('button', { name: 'Collapse row' });
    expect(collapse).toHaveAttribute('aria-expanded', 'true');
    fireEvent.keyDown(collapse, { key: 'Enter' });
    expect(screen.queryByTestId('expanded')).not.toBeInTheDocument();
  });

  it('does not render a toggle when isExpandable is false for a row', () => {
    renderTable({
      renderExpanded: (item) => <div>{item.name}-detail</div>,
      isExpandable: (item) => item.id === '1',
    });
    expect(screen.getAllByRole('button', { name: 'Expand row' }).length).toBe(1);
  });

  it('gives a cell its full text as a tooltip only while the text is cut off', () => {
    renderTable();
    const cell = screen.getByText('beta').closest('.cell-clip') as HTMLElement;
    fireEvent.mouseEnter(cell);
    expect(cell).not.toHaveAttribute('title');
    Object.defineProperty(cell, 'clientWidth', { value: 100, configurable: true });
    Object.defineProperty(cell, 'scrollWidth', { value: 900, configurable: true });
    fireEvent.mouseEnter(cell);
    expect(cell).toHaveAttribute('title', 'beta');
  });

  it('sorts all rows before it cuts them into pages', () => {
    const rows = Array.from({ length: 45 }, (_, i) => ({ id: String(i), name: `n-${44 - i}`, state: 'Ready', count: i }));
    renderTable({ rows, sortKey: 'name', sortOrder: 'asc', onSort: vi.fn() });
    const names = () => Array.from(screen.getByRole('table').querySelectorAll('tbody tr')).map((r) => r.querySelector('td')?.textContent);
    expect(names()).toHaveLength(20);
    expect(names()[0]).toBe('n-0');
    const next = screen.getAllByRole('button', { name: 'Next' });
    fireEvent.click(next[next.length - 1]);
    fireEvent.click(next[next.length - 1]);
    expect(names()).toEqual(['n-40', 'n-41', 'n-42', 'n-43', 'n-44']);
    expect(next[next.length - 1]).toBeDisabled();
  });

  it('shows no page controls for a short list unless asked', () => {
    const { unmount } = renderTable();
    expect(screen.queryByRole('button', { name: 'Next' })).toBeNull();
    unmount();
    renderTable({ paged: true });
    expect(screen.getAllByRole('button', { name: 'Next' }).length).toBeGreaterThan(0);
  });
});
