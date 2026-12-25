/** The one style of form labels, text boxes and native selects. */
export const labelClass = 'block text-xs font-display font-medium text-stone-500 mb-1.5';

export const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm text-sm text-stone-700 placeholder:text-stone-400 focus:outline-none focus:ring-2 focus:ring-primary-500/30 focus:border-primary-500 disabled:bg-stone-50 disabled:text-stone-500 disabled:cursor-not-allowed';

export const monoInputClass = `${inputClass} font-mono placeholder:font-body`;

/** The arrow of a native select comes from index.css; the room for it is set here. */
export const selectClass = `${inputClass.replace('px-3', 'pl-3 pr-9')} h-[38px]`;
