import { useState } from "react";
import { IconCheck, IconCopy } from "./icons";
import { Button } from "./primitives";
import { toast } from "./Toast";

/** Copies text to the clipboard and says so for two seconds. */
export function CopyButton({ text, label = "Copy" }: { text: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      toast.error("The browser refused to copy", new Error("Select the text and copy it by hand."));
    }
  }
  return (
    <Button icon={copied ? <IconCheck /> : <IconCopy />} onClick={() => void copy()}>
      {copied ? "Copied" : label}
    </Button>
  );
}
