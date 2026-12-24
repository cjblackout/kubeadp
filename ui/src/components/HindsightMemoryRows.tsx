import TimeAgo from './TimeAgo';

export interface HindsightMemoryInfo {
  bank?: string;
  lastSuccessfulSave?: string;
  waitingItems?: number;
  lastError?: string;
}

export interface HindsightMemoryRowsProps {
  bank?: string;
  source?: string;
  memory?: HindsightMemoryInfo;
}

export default function HindsightMemoryRows({ bank, source, memory }: HindsightMemoryRowsProps) {
  const effectiveBank = memory?.bank || bank;
  const lastSave = memory?.lastSuccessfulSave;
  const waitingItems = memory?.waitingItems;
  const lastError = memory?.lastError;

  const hasAny =
    Boolean(effectiveBank) ||
    Boolean(source) ||
    Boolean(lastSave) ||
    waitingItems != null ||
    Boolean(lastError);

  if (!hasAny) {
    return null;
  }

  return (
    <>
      {effectiveBank && (
        <div>
          <dt className="text-xs font-display font-semibold text-stone-500">Memory Bank</dt>
          <dd className="mt-1 text-sm text-stone-800 font-mono">{effectiveBank}</dd>
        </div>
      )}
      {source && (
        <div>
          <dt className="text-xs font-display font-semibold text-stone-500">Memory Source</dt>
          <dd className="mt-1 text-sm text-stone-800">{source}</dd>
        </div>
      )}
      {lastSave && (
        <div>
          <dt className="text-xs font-display font-semibold text-stone-500">Last Save</dt>
          <dd className="mt-1 text-sm text-stone-800">
            <TimeAgo date={lastSave} />
          </dd>
        </div>
      )}
      {waitingItems != null && (
        <div>
          <dt className="text-xs font-display font-semibold text-stone-500">Waiting Items</dt>
          <dd className="mt-1 text-sm text-stone-800">{waitingItems}</dd>
        </div>
      )}
      {lastError && (
        <div>
          <dt className="text-xs font-display font-semibold text-stone-500">Last Error</dt>
          <dd className="mt-1 text-sm text-stone-800">{lastError}</dd>
        </div>
      )}
    </>
  );
}
