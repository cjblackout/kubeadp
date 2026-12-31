interface FactChipProps {
  label: string;
  /** Only the value: the label is the column header of a table. */
  valueOnly?: boolean;
  children: React.ReactNode;
}

/** One fact about an object beside its title, with its label: "Namespace | team-a". */
export default function FactChip({ label, valueOnly, children }: FactChipProps) {
  return (
    <span className="inline-flex max-w-full items-stretch overflow-hidden rounded-md border border-stone-300 text-xs" data-testid={`fact-${label.toLowerCase()}`}>
      {!valueOnly && <span className="shrink-0 bg-stone-100 px-2 py-0.5 text-stone-500">{label}</span>}
      <span className="fact-value min-w-0 break-words bg-white px-2 py-0.5 font-medium text-stone-700">{children}</span>
    </span>
  );
}
