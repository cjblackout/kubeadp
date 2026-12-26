import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import PageErrorBoundary from '../PageErrorBoundary';

let broken = true;
function Page() {
  if (broken) throw new TypeError('o.map is not a function');
  return <p>Page content</p>;
}

describe('PageErrorBoundary', () => {
  beforeEach(() => {
    broken = true;
    vi.spyOn(console, 'error').mockImplementation(() => {});
  });
  afterEach(() => vi.restoreAllMocks());

  const view = () =>
    render(
      <MemoryRouter>
        <nav>Navigation</nav>
        <PageErrorBoundary>
          <Page />
        </PageErrorBoundary>
      </MemoryRouter>
    );

  it('keeps the rest of the console and names the error', () => {
    view();
    expect(screen.getByText('Navigation')).toBeInTheDocument();
    expect(screen.getByRole('alert')).toHaveTextContent('Page Not Displayed');
    expect(screen.getByRole('alert')).toHaveTextContent('o.map is not a function');
  });

  it('renders the page again on retry', () => {
    view();
    broken = false;
    fireEvent.click(screen.getByRole('button', { name: /retry/i }));
    expect(screen.getByText('Page content')).toBeInTheDocument();
  });
});
