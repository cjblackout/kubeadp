import React from 'react';
import { describe, it, expect, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import CollapsibleSection, { SectionBadge } from '../CollapsibleSection';

describe('CollapsibleSection', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('renders top-level section with description, badge, aria attributes, and keeps content mounted', () => {
    const { container } = render(
      <CollapsibleSection
        id="sec-test"
        title="Identity"
        description="Name and namespace."
        badge={<SectionBadge>2</SectionBadge>}
        defaultOpen
      >
        <input aria-label="Test Input" defaultValue="hello" />
      </CollapsibleSection>,
    );

    const section = container.querySelector('#sec-test')!;
    expect(section).toHaveAttribute('data-collapsible-level', 'section');
    const btn = screen.getByRole('button', { name: /Identity/i });
    expect(btn).toHaveAttribute('aria-expanded', 'true');
    expect(btn).toHaveAttribute('aria-controls', 'sec-test-content');
    expect(screen.getByText('Name and namespace.')).toBeInTheDocument();
    expect(screen.getByText('2')).toBeInTheDocument();

    // Closing keeps the content mounted (hidden)
    fireEvent.click(btn);
    expect(btn).toHaveAttribute('aria-expanded', 'false');
    const content = container.querySelector('#sec-test-content')!;
    expect(content).toHaveAttribute('hidden');
    expect(content.querySelector('input')).toHaveValue('hello');
  });

  it('renders subsection closed by default, without description, and remembers state', () => {
    const { unmount } = render(
      <CollapsibleSection
        id="sub-test"
        level="subsection"
        title="Contexts"
        description="Should not be rendered on subsections."
        badge={<SectionBadge>3</SectionBadge>}
        defaultOpen
      >
        <div>Inner Content</div>
      </CollapsibleSection>,
    );

    const btn = screen.getByRole('button', { name: /Contexts/i });
    expect(btn).toHaveAttribute('aria-expanded', 'false');
    expect(btn.closest('section')).toHaveAttribute('data-collapsible-level', 'subsection');
    expect(screen.queryByText('Should not be rendered on subsections.')).not.toBeInTheDocument();
    expect(screen.getByText('3')).toBeInTheDocument();

    fireEvent.click(btn);
    expect(btn).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Inner Content')).toBeVisible();
    unmount();

    // Remount remembers open state from localStorage
    render(
      <CollapsibleSection id="sub-test" level="subsection" title="Contexts">
        <div>Inner Content</div>
      </CollapsibleSection>,
    );
    expect(screen.getByRole('button', { name: /Contexts/i })).toHaveAttribute('aria-expanded', 'true');
  });

  it('auto-opens subsection and shows red dot when hasError is true', () => {
    const { rerender } = render(
      <CollapsibleSection id="sub-err" level="subsection" title="Scheduling" hasError={false}>
        <div>Scheduling Fields</div>
      </CollapsibleSection>,
    );

    expect(screen.getByRole('button', { name: /Scheduling/i })).toHaveAttribute('aria-expanded', 'false');
    expect(screen.queryByLabelText('Contains validation error')).not.toBeInTheDocument();

    rerender(
      <CollapsibleSection id="sub-err" level="subsection" title="Scheduling" hasError={true}>
        <div>Scheduling Fields</div>
      </CollapsibleSection>,
    );

    expect(screen.getByRole('button', { name: /Scheduling/i })).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByLabelText('Contains validation error')).toBeInTheDocument();
  });
});
