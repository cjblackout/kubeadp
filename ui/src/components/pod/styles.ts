// Shared form styling for pod configuration editors.
// Stone palette variables are inverted automatically under `.dark` in index.css,
// so stone utility classes never use `dark:` prefixes.

export const podLabelClass =
  'block text-xs font-display font-medium text-stone-600 mb-1';

export const podHelpClass = 'text-xs text-stone-500 mt-1';

export const podErrorClass = 'text-xs text-red-600 dark:text-red-400 mt-1';

export const podInputClass =
  'block w-full px-3 py-1.5 rounded-lg border border-stone-200 bg-white shadow-sm focus:outline-none focus:border-primary-500 focus:ring-1 focus:ring-primary-200 text-sm text-stone-800 placeholder:text-stone-400';

export const podMonoInputClass = `${podInputClass} font-mono placeholder:font-body`;

export const podButtonSecondaryClass =
  'inline-flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg border border-stone-200 bg-white text-xs font-medium text-stone-700 hover:bg-stone-50 transition-colors';

export const podButtonDangerClass =
  'inline-flex items-center px-2 py-1 rounded-lg text-xs font-medium text-red-600 dark:text-red-400 hover:bg-red-50 dark:hover:bg-red-950/30 transition-colors';

export const podCardClass =
  'rounded-lg border border-stone-200 bg-stone-50/50 p-3 space-y-3';
