import { describe, it, expect } from 'vitest';
import { screen } from '@testing-library/react';
import { renderWithProviders } from '../../test/utils';
import Breadcrumbs from '../Breadcrumbs';

describe('Breadcrumbs', () => {
  it('renders all breadcrumb items', () => {
    renderWithProviders(
      <Breadcrumbs items={[
        { label: 'Home', to: '/' },
        { label: 'Jobs', to: '/jobs' },
        { label: 'my-job' },
      ]} />
    );

    expect(screen.getByText('Home')).toBeInTheDocument();
    expect(screen.getByText('Jobs')).toBeInTheDocument();
    expect(screen.getByText('my-job')).toBeInTheDocument();
  });

  it('renders links for items with "to" property', () => {
    renderWithProviders(
      <Breadcrumbs items={[
        { label: 'Jobs', to: '/jobs' },
        { label: 'current' },
      ]} />
    );

    const link = screen.getByText('Jobs');
    expect(link.tagName).toBe('A');
    expect(link).toHaveAttribute('href', '/jobs');
  });

  it('renders plain text for the last item (no "to")', () => {
    renderWithProviders(
      <Breadcrumbs items={[
        { label: 'Jobs', to: '/jobs' },
        { label: 'my-job' },
      ]} />
    );

    const lastItem = screen.getByText('my-job');
    expect(lastItem.tagName).toBe('SPAN');
    expect(lastItem.className).toContain('font-medium');
  });

  it('has proper aria label', () => {
    renderWithProviders(
      <Breadcrumbs items={[{ label: 'Home' }]} />
    );

    expect(screen.getByLabelText('Breadcrumb')).toBeInTheDocument();
  });

  it('renders separator between items', () => {
    const { container } = renderWithProviders(
      <Breadcrumbs items={[
        { label: 'A', to: '/' },
        { label: 'B', to: '/b' },
        { label: 'C' },
      ]} />
    );

    // SVG separators between items (2 separators for 3 items)
    const svgs = container.querySelectorAll('svg');
    expect(svgs.length).toBe(2);
  });

  it('does not render separator before first item', () => {
    const { container } = renderWithProviders(
      <Breadcrumbs items={[{ label: 'Only' }]} />
    );

    const svgs = container.querySelectorAll('svg');
    expect(svgs.length).toBe(0);
  });
});
