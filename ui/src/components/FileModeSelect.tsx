import Choice from './Choice';

const MODES = [
  { value: '0400', label: '0400 (owner: read)' },
  { value: '0440', label: '0440 (owner and group: read)' },
  { value: '0444', label: '0444 (all: read)' },
  { value: '0600', label: '0600 (owner: read, write)' },
  { value: '0640', label: '0640 (owner: read, write; group: read)' },
  { value: '0644', label: '0644 (owner: read, write; all: read)' },
  { value: '0700', label: '0700 (owner: read, write, execute)' },
  { value: '0755', label: '0755 (owner: read, write, execute; all: read, execute)' },
];

export const FILE_MODE_RE = /^[0-7]{3,4}$/;
/** The spec holds the mode as a decimal number. */
export const fileModeText = (mode?: number): string => (mode == null ? '' : mode.toString(8).padStart(4, '0'));
export const fileModeNumber = (text: string): number | undefined => (FILE_MODE_RE.test(text.trim()) ? parseInt(text, 8) : undefined);

interface FileModeSelectProps {
  id?: string;
  value: string;
  onChange: (octal: string) => void;
  /** Mode that applies without a choice. */
  defaultMode: string;
  disabled?: boolean;
  'aria-label'?: string;
}

/** File permissions in octal notation. */
export default function FileModeSelect({ defaultMode, ...choice }: FileModeSelectProps) {
  return <Choice {...choice} options={MODES} emptyLabel={`Default (${defaultMode})`} example="0600" />;
}
