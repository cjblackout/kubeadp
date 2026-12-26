import { fireEvent, screen, waitFor } from '@testing-library/react';
import { expect } from 'vitest';

/** Opens every closed Advanced part that is on the page, also those in list entries. */
export function openAdvanced(): void {
  document
    .querySelectorAll<HTMLButtonElement>('section[id$="-advanced"] > button[aria-expanded="false"]')
    .forEach((button) => fireEvent.click(button));
}

/** Opens the optional section of a form with this element id. */
export function openSection(id: string): HTMLElement {
  const section = document.getElementById(id)!;
  const button = section.querySelector<HTMLButtonElement>('button[aria-expanded="false"]');
  if (button) fireEvent.click(button);
  return section;
}

/** Picks an entry of a dropdown by its element id. */
export async function pick(id: string, name: string | RegExp): Promise<void> {
  await waitFor(() => expect(document.getElementById(id)).toBeEnabled());
  fireEvent.click(document.getElementById(id)!);
  fireEvent.click(await screen.findByRole('option', { name }));
}

/** The text of one table column, without the header row. */
export function columnTexts(column: number): string[] {
  return Array.from(document.querySelectorAll('tbody tr')).map(
    (row) => row.children[column]?.textContent ?? '',
  );
}
