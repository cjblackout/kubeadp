import { useEffect, useRef } from 'react';

const FOCUSABLE = ':is(a[href], button, input, textarea, [tabindex="0"]):not(:disabled)';

/**
 * Keyboard handling of a panel on top of the page: the focus starts in it,
 * stays in it and goes back to where it was; Escape closes the panel unless a
 * control inside (an open list) has used the key.
 */
export function useModal<T extends HTMLElement>(open: boolean, onClose: () => void) {
  const ref = useRef<T>(null);
  const close = useRef(onClose);
  close.current = onClose;

  useEffect(() => {
    const panel = ref.current;
    if (!open || !panel) return;
    const opener = document.activeElement;
    const stops = () =>
      Array.from(panel.querySelectorAll<HTMLElement>('*')).filter((el) => el.matches(FOCUSABLE));
    if (!panel.contains(opener)) (panel.querySelector<HTMLElement>('input:not(:disabled)') ?? stops()[0])?.focus();

    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return;
      // A question on top of the panel handles its own keys.
      if (document.querySelector('dialog[open]')) return;
      if (e.key === 'Escape') close.current();
      if (e.key !== 'Tab') return;
      const all = stops();
      const inside = panel.contains(document.activeElement);
      const edge = e.shiftKey ? all[0] : all[all.length - 1];
      if (inside && document.activeElement !== edge) return;
      e.preventDefault();
      (e.shiftKey ? all[all.length - 1] : all[0])?.focus();
    };
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('keydown', onKeyDown);
      if (opener instanceof HTMLElement) opener.focus();
    };
  }, [open]);

  return ref;
}
