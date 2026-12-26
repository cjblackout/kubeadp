/** The one style of form labels and text boxes. */
export const labelClass = 'block text-[13px] font-medium text-stone-700 mb-1.5';

/** Help below a field: the unit, the default or the effect. */
export const hintClass = 'mt-1.5 text-xs text-stone-500';
export const errorClass = 'mt-1.5 text-xs text-red-600 dark:text-red-400';

export const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm text-sm text-stone-700 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500 disabled:bg-stone-50 disabled:text-stone-500 disabled:cursor-not-allowed';

/** Added to a text box whose value is missing or wrong. */
export const invalidClass = '!border-red-500 focus:ring-red-500/30';

export const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

/** The one style of the main button of a page, form or empty state. */
export const primaryButtonClass =
  'inline-flex items-center justify-center gap-2 px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50 disabled:cursor-not-allowed transition-colors shadow-sm focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500';

/** A link in a hint. */
export const linkClass = 'font-medium text-primary-600 dark:text-primary-400 underline';
