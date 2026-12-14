import { type ReasonFamily, reasonInfo } from "../lib/reasons";
import { Badge, type Tone } from "./primitives";

/**
 * A reason code as a badge with its plain label; the sentence, and the
 * server's detail when there is one, are a tap or a focus away. The code
 * itself is kept in `data-code` and at the end of the explanation.
 */
export function ReasonBadge({ code, family, tone = "warn", detail }: { code: string; family?: ReasonFamily; tone?: Tone; detail?: string | null | undefined }) {
  const info = reasonInfo(code, family);
  const help = (
    <>
      {info.text ? <span className="block">{info.text}</span> : null}
      {detail ? <span className="mt-1 block text-muted wrap-anywhere">{detail}</span> : null}
      <span className="mt-1 block font-mono text-2xs text-faint">{code}</span>
    </>
  );
  return (
    <span data-code={code} className="inline-flex">
      <Badge tone={tone} help={help}>
        {info.label}
      </Badge>
    </span>
  );
}

/** A reason in a sentence: the label in bold, then what it means. For places with room to say it inline. */
export function ReasonLine({ code, family, detail, className }: { code: string; family?: ReasonFamily; detail?: string | null | undefined; className?: string }) {
  const info = reasonInfo(code, family);
  return (
    <span data-code={code} className={className}>
      <strong className="font-medium">{info.label}</strong>
      {info.text ? <>: {info.text}</> : null}
      {detail ? <span className="block text-faint wrap-anywhere">{detail}</span> : null}
    </span>
  );
}
