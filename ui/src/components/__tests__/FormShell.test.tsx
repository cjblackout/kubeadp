import React from 'react';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import FormShell, { FormSectionConfig } from '../FormShell';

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
      hasError: secondHasError,
      render: () => <div>Body Two</div>,
    },
  ];

  it('opens the first section by default and keeps others collapsed', () => {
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

  it('expands and collapses all sections via Expand All / Collapse All', () => {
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
    expect(screen.queryByText('Body One')).not.toBeInTheDocument();
    expect(screen.queryByText('Body Two')).not.toBeInTheDocument();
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
