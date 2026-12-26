/** The open list of every dropdown and suggestion field. */
export const menuClass = 'bg-white border border-stone-200 rounded-lg shadow-lg animate-fade-in overflow-hidden';

export type MenuSize = 'sm' | 'md';

/** Text size of the entries: a compact control in a toolbar, or a form field. */
export const menuTextClass = (size: MenuSize) => (size === 'sm' ? 'text-xs' : 'text-sm');

export const menuGroupClass = 'px-3 pt-2 pb-1 text-[10px] font-semibold text-stone-400';

export const menuSearchClass =
  'w-full px-2.5 py-1.5 border border-stone-200 rounded-md bg-stone-50 focus:bg-white focus:border-primary-300 focus:ring-1 focus:ring-primary-100 focus:outline-none text-stone-600 placeholder:text-stone-400 transition-colors';

export function menuItemClass(state: { selected?: boolean; highlighted?: boolean; disabled?: boolean } = {}) {
  const look = state.disabled
    ? 'text-stone-300 cursor-not-allowed'
    : state.selected
      ? 'bg-primary-50 dark:bg-primary-900/30 text-primary-700 dark:text-primary-300 font-medium'
      : state.highlighted
        ? 'bg-stone-100 text-stone-800'
        : 'text-stone-600 hover:bg-stone-50';
  return `w-full text-left px-3 py-1.5 transition-colors ${look}`;
}
