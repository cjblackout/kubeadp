import { fireEvent } from '@testing-library/react';

/** Opens every closed Advanced part that is on the page, also those in list entries. */
export function openAdvanced(): void {
  document
    .querySelectorAll<HTMLButtonElement>('section[id$="-advanced"] > button[aria-expanded="false"]')
    .forEach((button) => fireEvent.click(button));
}

/** The text of one table column, without the header row. */
export function columnTexts(column: number): string[] {
  return Array.from(document.querySelectorAll('tbody tr')).map(
    (row) => row.children[column]?.textContent ?? '',
  );
}
