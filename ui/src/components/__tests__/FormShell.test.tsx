import React from 'react';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, fireEvent, act } from '@testing-library/react';
import FormShell, { FormSectionConfig, countSet } from '../FormShell';

describe('FormShell', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  const makeSections = (secondHasError = false): FormSectionConfig[] => [
    {
      id: 'sec-one',
      title: 'Section One',
      render: () => <div>Body One</div>,
    },
    {
      id: 'sec-two',
      title: 'Section Two',
      group: 'Optional',
      hasError: secondHasError,
      render: () => <div>Body Two</div>,
    },
    { id: 'sec-three', title: 'Section Three', group: 'Optional', render: () => <div>Body Three</div> },
  ];

  const withAdvanced = (setCount: number, hasError = false): FormSectionConfig[] => [
    makeSections()[0],
    {
      id: 'sec-two',
      title: 'Section Two',
      group: 'Optional',
      render: () => <div>Body Two</div>,
      advanced: { setCount, hasError, render: () => <div>Fine Settings</div> },
    },
    makeSections()[2],
  ];
  const shell = (sections: FormSectionConfig[], kind = 'test-advanced') => (
    <FormShell kind={kind} mode="create" title="New Item" sections={sections} onSubmit={vi.fn()} onCancel={vi.fn()} />
  );

  it('keeps the Advanced part closed, counts its values and remembers its state', () => {
    const { unmount } = render(shell(withAdvanced(2)));
    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    expect(screen.queryByText('Fine Settings')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^Advanced\s*2 Set/ }));
    expect(screen.getByText('Fine Settings')).toBeVisible();
    unmount();

    render(shell(withAdvanced(0)));
    expect(screen.getByText('Fine Settings')).toBeVisible();
    expect(screen.getByRole('button', { name: /^Advanced$/ })).toBeInTheDocument();
    expect(screen.queryByText(/ Set$/)).not.toBeInTheDocument();
  });

  it('opens the section and its Advanced part when a field in it has an error', () => {
    const { rerender } = render(shell(withAdvanced(1), 'test-advanced-error'));
    expect(screen.queryByText('Body Two')).not.toBeInTheDocument();
    rerender(shell(withAdvanced(1, true), 'test-advanced-error'));
    expect(screen.getByText('Fine Settings')).toBeVisible();
    expect(screen.getByLabelText('Section has errors')).toBeInTheDocument();
  });

  it('asks before a changed form is left', () => {
    const onCancel = vi.fn();
    const sections: FormSectionConfig[] = [
      { id: 'sec-one', title: 'Section One', render: () => <input aria-label="Field" defaultValue="" /> },
    ];
    render(
      <FormShell kind="test-discard" mode="create" title="New Item" sections={sections} onSubmit={vi.fn()} onCancel={onCancel} />,
    );
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onCancel).toHaveBeenCalledTimes(1);

    fireEvent.change(screen.getByLabelText('Field'), { target: { value: 'x' } });
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    expect(onCancel).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole('button', { name: 'Keep Editing' }));
    expect(onCancel).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }));
    expect(onCancel).toHaveBeenCalledTimes(2);
  });

  it('counts only values that are set', () => {
    expect(countSet('', '  ', undefined, null, [], {}, { a: '' }, false)).toBe(0);
    expect(countSet('a', 0, ['x'], { a: { b: 1 } }, true, 'false')).toBe(6);
  });

  it('keeps the main sections open and the optional ones closed', () => {
    render(
      <FormShell
        kind="test-kind"
        mode="create"
        title="New Item"
        sections={makeSections()}
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    expect(screen.getByText('Body One')).toBeInTheDocument();
    expect(screen.queryByText('Body Two')).not.toBeInTheDocument();
  });

  it('expands and collapses the optional sections via Expand All / Collapse All', () => {
    render(
      <FormShell
        kind="test-expand"
        mode="create"
        title="New Item"
        sections={makeSections()}
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    expect(screen.getByText('Body One')).toBeInTheDocument();
    expect(screen.getByText('Body Two')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Collapse All' }));
    expect(screen.getByText('Body One')).toBeVisible();
    expect(screen.getByText('Body Two')).not.toBeVisible();
  });

  it('auto-expands sections with validation errors', () => {
    render(
      <FormShell
        kind="test-err"
        mode="create"
        title="New Item"
        sections={makeSections(true)}
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    expect(screen.getByText('Body Two')).toBeInTheDocument();
  });

  it('remembers section collapse state per kind in localStorage', () => {
    const { unmount } = render(
      <FormShell
        kind="persist-kind"
        mode="create"
        title="New Item"
        sections={makeSections()}
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Expand All' }));
    unmount();

    render(
      <FormShell
        kind="persist-kind"
        mode="create"
        title="New Item"
        sections={makeSections()}
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    expect(screen.getByText('Body Two')).toBeInTheDocument();
  });

  it('shows Changes summary toggle in edit mode', () => {
    render(
      <FormShell
        kind="edit-kind"
        mode="edit"
        title="Edit Item"
        sections={makeSections()}
        changes={['Profile: "a" → "b"']}
        isDirty
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    const toggle = screen.getByRole('button', { name: 'Changes (1)' });
    fireEvent.click(toggle);
    expect(screen.getByText('Pending Changes (1)')).toBeInTheDocument();
    expect(screen.getByText(/Profile: "a" → "b"/)).toBeInTheDocument();
  });
});

describe('FormShell scroll-spy', () => {
  let observerCallback: IntersectionObserverCallback | null = null;
  let observedElements: Element[] = [];
  let originalIntersectionObserver: typeof IntersectionObserver | undefined;
  let originalMatchMedia: typeof window.matchMedia | undefined;

  const makeThreeSections = (): FormSectionConfig[] => [
    {
      id: 'sec-one',
      title: 'Section One',
      render: () => <div>Body One</div>,
    },
    {
      id: 'sec-two',
      title: 'Section Two',
      hasError: true,
      render: () => <div>Body Two</div>,
    },
    {
      id: 'sec-three',
      title: 'Section Three',
      render: () => <div>Body Three</div>,
    },
  ];

  beforeEach(() => {
    localStorage.clear();
    observerCallback = null;
    observedElements = [];
    originalIntersectionObserver = globalThis.IntersectionObserver;
    originalMatchMedia = window.matchMedia;

    class MockIntersectionObserver implements IntersectionObserver {
      readonly root: Element | Document | null = null;
      readonly rootMargin: string = '';
      readonly thresholds: ReadonlyArray<number> = [];
      constructor(cb: IntersectionObserverCallback) {
        observerCallback = cb;
      }
      observe(target: Element) {
        observedElements.push(target);
      }
      unobserve() {}
      disconnect() {}
      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
    }

    globalThis.IntersectionObserver = MockIntersectionObserver;
  });

  afterEach(() => {
    vi.useRealTimers();
    if (originalIntersectionObserver) {
      globalThis.IntersectionObserver = originalIntersectionObserver;
    } else {
      delete (globalThis as { IntersectionObserver?: typeof IntersectionObserver }).IntersectionObserver;
    }
    if (originalMatchMedia) {
      window.matchMedia = originalMatchMedia;
    }
  });

  const triggerIntersection = (target: Element, isIntersecting: boolean) => {
    expect(observerCallback).not.toBeNull();
    act(() => {
      observerCallback!(
        [
          {
            target,
            isIntersecting,
            intersectionRatio: isIntersecting ? 1 : 0,
            boundingClientRect: target.getBoundingClientRect(),
            intersectionRect: target.getBoundingClientRect(),
            rootBounds: null,
            time: Date.now(),
          } as IntersectionObserverEntry,
        ],
        {} as IntersectionObserver,
      );
    });
  };

  it('updates active nav entry and aria-current when sections enter view', () => {
    render(
      <FormShell
        kind="spy-enter"
        mode="create"
        title="New Item"
        sections={makeThreeSections()}
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    const nav = screen.getByRole('navigation', { name: 'Form sections' });
    const navButtons = nav.querySelectorAll('button');
    expect(navButtons).toHaveLength(3);
    expect(navButtons[0]).toHaveAttribute('aria-current', 'location');
    expect(navButtons[1]).not.toHaveAttribute('aria-current');
    expect(observedElements.map((el) => el.id)).toEqual(['sec-one', 'sec-two', 'sec-three']);

    // Entering section 2 makes it active and preserves its error marker
    const secTwo = document.getElementById('sec-two')!;
    triggerIntersection(secTwo, true);
    expect(navButtons[1]).toHaveAttribute('aria-current', 'location');
    expect(navButtons[0]).not.toHaveAttribute('aria-current');
    expect(navButtons[1].querySelector('[aria-label="Section has errors"]')).toBeInTheDocument();

    // Entering section 3 makes it active
    const secThree = document.getElementById('sec-three')!;
    triggerIntersection(secThree, true);
    expect(navButtons[2]).toHaveAttribute('aria-current', 'location');
    expect(navButtons[1]).not.toHaveAttribute('aria-current');
  });

  it('sets active on nav click and suppresses observer events during programmatic scroll', () => {
    vi.useFakeTimers();

    render(
      <FormShell
        kind="spy-click"
        mode="create"
        title="New Item"
        sections={makeThreeSections()}
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    const secOne = document.getElementById('sec-one')!;
    const secThree = document.getElementById('sec-three')!;
    const scrollIntoViewMock = vi.fn();
    secThree.scrollIntoView = scrollIntoViewMock;

    const nav = screen.getByRole('navigation', { name: 'Form sections' });
    const navButtons = nav.querySelectorAll('button');

    fireEvent.click(navButtons[2]);
    expect(navButtons[2]).toHaveAttribute('aria-current', 'location');
    expect(scrollIntoViewMock).toHaveBeenCalledWith({ behavior: 'smooth', block: 'start' });

    // Observer fires for section 1 during smooth scroll -> must be ignored
    triggerIntersection(secOne, true);
    expect(navButtons[2]).toHaveAttribute('aria-current', 'location');
    expect(navButtons[0]).not.toHaveAttribute('aria-current');

    // After scroll settles, observer events update active section again
    act(() => {
      vi.advanceTimersByTime(700);
    });
    triggerIntersection(secOne, true);
    expect(navButtons[0]).toHaveAttribute('aria-current', 'location');
    expect(navButtons[2]).not.toHaveAttribute('aria-current');
  });

  it('uses auto scroll behavior when prefers-reduced-motion is enabled', () => {
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query === '(prefers-reduced-motion: reduce)',
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }));

    render(
      <FormShell
        kind="spy-motion"
        mode="create"
        title="New Item"
        sections={makeThreeSections()}
        onSubmit={vi.fn()}
        onCancel={vi.fn()}
      />,
    );

    const secTwo = document.getElementById('sec-two')!;
    const scrollIntoViewMock = vi.fn();
    secTwo.scrollIntoView = scrollIntoViewMock;

    const nav = screen.getByRole('navigation', { name: 'Form sections' });
    const navButtons = nav.querySelectorAll('button');
    fireEvent.click(navButtons[1]);

    expect(scrollIntoViewMock).toHaveBeenCalledWith({ behavior: 'auto', block: 'start' });
  });
});
