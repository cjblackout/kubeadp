/** The one style of form labels, text boxes and native selects. */
export const labelClass = 'block text-xs font-display font-medium text-stone-500 mb-1.5';

export const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm text-sm text-stone-700 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500 disabled:bg-stone-50 disabled:text-stone-500 disabled:cursor-not-allowed';

export const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

/** The arrow of a native select comes from index.css; the room for it is set here. */
export const selectClass = `${inputClass.replace('px-3', 'pl-3 pr-9')} h-[38px]`;

/** The one style of the main button of a page, form or empty state. */
export const primaryButtonClass =
  'inline-flex items-center justify-center gap-2 px-4 py-2 text-sm font-medium rounded-lg bg-primary-600 text-white hover:bg-primary-700 disabled:opacity-50 disabled:cursor-not-allowed transition-colors shadow-sm focus:outline-none focus-visible:ring-2 focus-visible:ring-primary-500';

/** The main button in a row of icon buttons, as high as they are. */
export const primaryButtonSmClass = primaryButtonClass
  .replace('gap-2 px-4 py-2 text-sm', 'gap-1.5 h-10 sm:h-[30px] px-3 text-xs');
