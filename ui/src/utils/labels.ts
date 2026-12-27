// Kubernetes label keys used for filtering
export const LABEL_AGENT = 'kubeadp.io/agent';
export const LABEL_AGENT_TEMPLATE = 'kubeadp.io/agent-template';
export const LABEL_CRONJOB = 'kubeadp.io/cronjob';

// Template filter sentinel values
export const FILTER_HAS_TEMPLATE = 'has-template';
export const FILTER_NO_TEMPLATE = 'no-template';

/**
 * Appends a label expression to an existing label selector string.
 * Handles empty base selectors correctly.
 */
export function appendLabelSelector(base: string, addition: string): string {
  return base ? `${base},${addition}` : addition;
}

const LABEL_NAME = '[A-Za-z0-9]([-A-Za-z0-9_.]*[A-Za-z0-9])?';
const LABEL_KEY = `([a-z0-9]([-a-z0-9.]*[a-z0-9])?/)?${LABEL_NAME}`;
const REQUIREMENT = new RegExp(
  `^\\s*(!\\s*${LABEL_KEY}|${LABEL_KEY}(\\s*(==?|!=)\\s*(${LABEL_NAME})?|\\s+(in|notin)\\s*\\([^()]*\\))?)\\s*$`,
);

/** The message for a label selector the server would refuse; null when it is valid or empty. */
export function labelSelectorError(selector: string): string | null {
  if (!selector.trim()) return null;
  // Commas inside the parentheses of a set belong to the set.
  const parts = selector.split(/,(?![^(]*\))/);
  return parts.every((p) => REQUIREMENT.test(p)) ? null : 'Not a label selector, for example app=myapp,tier in (a, b).';
}
