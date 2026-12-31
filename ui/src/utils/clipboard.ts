// Copyright Contributors to the kubeadp project

/**
 * copyToClipboard writes text to the system clipboard.
 * Resolves false when the clipboard is unavailable (insecure origin)
 * or the write is denied, so the caller can show a failure instead
 * of silently dropping the copy.
 */
export async function copyToClipboard(text: string): Promise<boolean> {
  try {
    const clipboard = navigator.clipboard;
    if (!clipboard || typeof clipboard.writeText !== 'function') return false;
    await clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}
