import { describe, it, expect } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import CreateMenu, { CREATE_MENU_ITEMS } from '../CreateMenu';

function renderMenu() {
  return render(
    <MemoryRouter>
      <CreateMenu />
    </MemoryRouter>,
  );
}

describe('CreateMenu', () => {
  it('opens on click, lists all create items, and closes on Escape returning focus', () => {
    renderMenu();
    const btn = screen.getByRole('button', { name: 'Create' });
    expect(btn).toHaveAttribute('aria-expanded', 'false');

    fireEvent.click(btn);
    expect(btn).toHaveAttribute('aria-expanded', 'true');
    for (const item of CREATE_MENU_ITEMS) {
      expect(screen.getByRole('menuitem', { name: item.label })).toBeInTheDocument();
    }

    fireEvent.keyDown(btn, { key: 'Escape' });
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    expect(btn).toHaveAttribute('aria-expanded', 'false');
    expect(document.activeElement).toBe(btn);
  });

  it('navigates items with ArrowDown/ArrowUp and closes on outside click', () => {
    renderMenu();
    const btn = screen.getByRole('button', { name: 'Create' });
    fireEvent.click(btn);

    const first = screen.getByRole('menuitem', { name: 'Job' });
    const second = screen.getByRole('menuitem', { name: 'Cron Job' });
    expect(document.activeElement).toBe(first);

    fireEvent.keyDown(first, { key: 'ArrowDown' });
    expect(document.activeElement).toBe(second);

    fireEvent.keyDown(second, { key: 'ArrowUp' });
    expect(document.activeElement).toBe(first);

    fireEvent.mouseDown(document.body);
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
  });
});
