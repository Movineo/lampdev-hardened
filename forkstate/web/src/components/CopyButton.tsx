import { useState } from "react";

export function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState(false);

  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      setCopyError(false);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      setCopyError(true);
    }
  }

  return (
    <button
      aria-label={`Copy ${label}`}
      className="copy-button"
      onClick={(event) => {
        event.stopPropagation();
        void copy();
      }}
      onKeyDown={(event) => event.stopPropagation()}
      onMouseDown={(event) => event.stopPropagation()}
      title={copyError ? "Clipboard access was blocked" : copied ? "Copied" : `Copy ${label}`}
      type="button"
    >
      <svg aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="1.6" viewBox="0 0 16 16">
        <rect height="9.5" rx="1.5" width="8.5" x="5.5" y="4.5" />
        <path d="M10.5 2.5h-7a1 1 0 0 0-1 1v8" />
      </svg>
      <span className="sr-only">{copyError ? "Copy failed" : copied ? "Copied" : "Copy"}</span>
    </button>
  );
}
