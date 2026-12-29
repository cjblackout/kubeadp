import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { ClipboardAddon } from '@xterm/addon-clipboard';
import { WebglAddon } from '@xterm/addon-webgl';
import { WebLinksAddon } from '@xterm/addon-web-links';
import '@xterm/xterm/css/xterm.css';

export const TERMINAL_THEME = {
  background: '#020617', // stone-950 of .always-dark
  foreground: '#e7e5e4', // stone-200
  cursor: '#10b981',     // emerald-500
  selectionBackground: '#44403c', // stone-700
} as const;

export function createXterm(container: HTMLElement): { term: Terminal; fitAddon: FitAddon } {
  const term = new Terminal({
    cursorBlink: true,
    fontSize: 13,
    fontFamily: 'ui-monospace, "SF Mono", Menlo, Monaco, "Cascadia Mono", monospace',
    theme: TERMINAL_THEME,
  });

  const fitAddon = new FitAddon();
  term.loadAddon(fitAddon);
  term.loadAddon(new ClipboardAddon());
  term.loadAddon(new WebLinksAddon());
  term.open(container);
  try {
    term.loadAddon(new WebglAddon());
  } catch {
    // fallback to canvas renderer
  }
  fitAddon.fit();

  return { term, fitAddon };
}
