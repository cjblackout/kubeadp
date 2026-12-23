import { createContext } from 'react';

/** Labels of the YAML fields that do not hold a valid value, by field id. */
export type InvalidYaml = Record<string, string>;

/** Lets a YAML field report to the form that it cannot be saved as it is. */
export const InvalidYamlContext = createContext<
  React.Dispatch<React.SetStateAction<InvalidYaml>> | undefined
>(undefined);

export function invalidYamlError(fields: InvalidYaml): string | undefined {
  const labels = Object.values(fields);
  return labels.length > 0 ? `Fix or clear the invalid YAML in: ${labels.join(', ')}.` : undefined;
}
