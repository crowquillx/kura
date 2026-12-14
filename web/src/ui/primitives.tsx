import {
  type ButtonHTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type SelectHTMLAttributes,
  type TextareaHTMLAttributes,
  useId,
} from "react";
import { describeError } from "../api/client";
import { cx, override } from "../lib/format";
import { IconAlert } from "./icons";
import { Tooltip } from "./Tooltip";

/* ---------- Button ---------- */

type Variant = "primary" | "secondary" | "ghost" | "danger";
type Size = "sm" | "md";

const VARIANT: Record<Variant, string> = {
  primary: "bg-accent text-accent-fg hover:bg-accent-strong border-transparent font-medium",
  secondary: "bg-raised text-fg hover:bg-hover border-line",
  ghost: "bg-transparent text-muted hover:text-fg hover:bg-hover border-transparent",
  danger: "bg-danger-soft text-danger hover:bg-danger hover:text-accent-fg border-danger/30",
};
const SIZE: Record<Size, string> = {
  sm: "h-8 px-2.5 text-xs gap-1.5 rounded-md",
  md: "h-9.5 px-3 text-sm gap-2 rounded-md",
};

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: Variant;
  size?: Size;
  busy?: boolean;
  icon?: ReactNode;
}

export function buttonClass(variant: Variant = "secondary", size: Size = "md", extra?: string): string {
  return override(
    cx(
      "inline-flex shrink-0 select-none items-center justify-center whitespace-nowrap border transition-colors [&>svg]:shrink-0",
      "disabled:cursor-not-allowed disabled:opacity-50",
      VARIANT[variant],
      SIZE[size],
    ),
    extra,
  );
}

export function Button({ variant, size, busy, icon, className, children, disabled, type, ...rest }: ButtonProps) {
  return (
    <button
      type={type ?? "button"}
      className={buttonClass(variant, size, className)}
      disabled={disabled || busy}
      aria-busy={busy || undefined}
      {...rest}
    >
      {busy ? <Spinner /> : icon}
      {children}
    </button>
  );
}

export interface IconButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  label: string;
  size?: Size;
  variant?: Variant;
}

export function IconButton({ label, size = "md", variant = "ghost", className, children, type, ...rest }: IconButtonProps) {
  return (
    <button
      type={type ?? "button"}
      aria-label={label}
      title={label}
      className={buttonClass(variant, size, cx(size === "sm" ? "w-7 px-0" : "w-8.5 px-0", className))}
      {...rest}
    >
      {children}
    </button>
  );
}

export function Spinner({ className }: { className?: string }) {
  return (
    <span
      aria-hidden="true"
      className={cx(
        "inline-block size-3.5 animate-spin rounded-full border-2 border-current border-r-transparent",
        className,
      )}
    />
  );
}

/* ---------- Form fields ---------- */

const control =
  "w-full min-w-0 rounded-md border border-line bg-surface px-2.5 text-sm text-fg transition-colors " +
  "hover:border-line-strong focus:border-accent focus:outline-none focus-visible:outline-2 " +
  "disabled:cursor-not-allowed disabled:opacity-60 aria-[invalid=true]:border-danger";

export function Input({ className, ...rest }: InputHTMLAttributes<HTMLInputElement>) {
  return <input className={override(`${control} h-9.5`, className)} {...rest} />;
}

export function Textarea({ className, ...rest }: TextareaHTMLAttributes<HTMLTextAreaElement>) {
  return <textarea className={override(`${control} min-h-20 py-2`, className)} {...rest} />;
}

export function Select({ className, children, ...rest }: SelectHTMLAttributes<HTMLSelectElement>) {
  return (
    <select className={override(`${control} h-9.5 pr-7`, className)} {...rest}>
      {children}
    </select>
  );
}

export interface FieldProps {
  label: string;
  hint?: ReactNode;
  error?: string | undefined;
  /** Receives the id, aria-describedby and aria-invalid for the control. */
  children: (a: { id: string; "aria-describedby": string | undefined; "aria-invalid": boolean | undefined }) => ReactNode;
  className?: string;
}

export function Field({ label, hint, error, children, className }: FieldProps) {
  const id = useId();
  const describedBy = [hint ? `${id}-hint` : "", error ? `${id}-err` : ""].filter(Boolean).join(" ") || undefined;
  return (
    <div className={cx("flex min-w-0 flex-col gap-1", className)}>
      <label htmlFor={id} className="text-xs font-medium text-muted">
        {label}
      </label>
      {children({ id, "aria-describedby": describedBy, "aria-invalid": error ? true : undefined })}
      {hint && !error ? (
        <p id={`${id}-hint`} className="text-xs text-faint">
          {hint}
        </p>
      ) : null}
      {error ? (
        <p id={`${id}-err`} className="text-xs text-danger">
          {error}
        </p>
      ) : null}
    </div>
  );
}

export interface CheckboxProps extends Omit<InputHTMLAttributes<HTMLInputElement>, "type"> {
  label: ReactNode;
  hint?: ReactNode;
}

export function Checkbox({ label, hint, className, ...rest }: CheckboxProps) {
  const id = useId();
  return (
    <div className={cx("flex items-start gap-2", className)}>
      <input
        id={id}
        type="checkbox"
        className="mt-0.75 size-4 shrink-0 rounded-sm accent-accent"
        aria-describedby={hint ? `${id}-hint` : undefined}
        {...rest}
      />
      <div className="min-w-0">
        <label htmlFor={id} className="text-sm text-fg">
          {label}
        </label>
        {hint ? (
          <p id={`${id}-hint`} className="text-xs text-faint">
            {hint}
          </p>
        ) : null}
      </div>
    </div>
  );
}

/* ---------- Badge ---------- */

export type Tone = "neutral" | "accent" | "ok" | "warn" | "danger" | "info";

const TONE: Record<Tone, string> = {
  neutral: "bg-raised text-muted border-line",
  accent: "bg-accent-soft text-accent border-accent/25",
  ok: "bg-ok-soft text-ok border-ok/25",
  warn: "bg-warn-soft text-warn border-warn/25",
  danger: "bg-danger-soft text-danger border-danger/25",
  info: "bg-info-soft text-info border-info/25",
};

export interface BadgeProps {
  tone?: Tone;
  children: ReactNode;
  className?: string;
  /** A hover-only hint. Prefer `help` for anything a person needs to know. */
  title?: string;
  /** What the badge means: shown on hover, keyboard focus and tap, and read by screen readers. */
  help?: ReactNode;
}

export function Badge({ tone = "neutral", children, className, title, help }: BadgeProps) {
  const cls = cx(
    "inline-flex h-5 shrink-0 items-center gap-1 whitespace-nowrap rounded-sm border px-1.5 text-2xs font-medium tnum",
    TONE[tone],
    className,
  );
  if (help) {
    return (
      <Tooltip toggle text={help}>
        <button type="button" className={cx(cls, "cursor-help underline decoration-current/40 decoration-dotted underline-offset-2")}>
          {children}
        </button>
      </Tooltip>
    );
  }
  return (
    <span title={title} className={cls}>
      {children}
    </span>
  );
}

const STATE_TONE: Record<string, Tone> = {
  // identification status
  auto: "info",
  review: "warn",
  confirmed: "ok",
  rejected: "danger",
  ignored: "neutral",
  // asset and mount state
  available: "ok",
  healthy: "ok",
  missing: "danger",
  mount_unavailable: "warn",
  retired: "neutral",
  // jobs
  queued: "neutral",
  running: "accent",
  succeeded: "ok",
  failed: "danger",
  cancelled: "neutral",
  // mapping
  mapped: "ok",
  default: "info",
  absent: "neutral",
  agreed: "ok",
  derived: "info",
  conflict: "danger",
  active: "ok",
  superseded: "neutral",
  // acquisitions (available, failed, mount_unavailable and retired are above)
  pending: "neutral",
  searching: "accent",
  submitted: "accent",
  processing: "accent",
  not_cached: "warn",
  temporarily_unavailable: "warn",
  auth_failure: "danger",
  permanently_removed: "danger",
  replacement_pending: "info",
  // search verdicts and backend audit outcomes
  grab: "ok",
  upgrade: "info",
  skip: "neutral",
  ok: "ok",
  requested: "neutral",
  error: "danger",
  refused: "warn",
  // evidence
  supports: "ok",
  conflicts: "danger",
  neutral: "neutral",
};

export function StateBadge({ value, className, help }: { value: string; className?: string; help?: ReactNode }) {
  return (
    <Badge tone={STATE_TONE[value] ?? "neutral"} className={className} help={help}>
      {value.replace(/_/g, " ")}
    </Badge>
  );
}

/* ---------- Layout bits ---------- */

export function Card({ children, className, ...rest }: { children: ReactNode; className?: string } & React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div className={cx("rounded-lg border border-line bg-surface", className)} {...rest}>
      {children}
    </div>
  );
}

export function CardHeader({ title, actions, description }: { title: ReactNode; actions?: ReactNode; description?: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 border-b border-line px-4 py-3">
      <div className="min-w-0">
        <h2 className="text-lg font-semibold tracking-tight">{title}</h2>
        {description ? <p className="mt-0.5 text-xs text-faint">{description}</p> : null}
      </div>
      {actions ? <div className="flex flex-wrap items-center gap-2">{actions}</div> : null}
    </div>
  );
}

export function PageHeader({ title, description, actions }: { title: ReactNode; description?: ReactNode; actions?: ReactNode }) {
  return (
    <header className="mb-6 flex flex-wrap items-center justify-between gap-3">
      <div className="min-w-0">
        <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
        {description ? <p className="mt-1 max-w-[70ch] text-sm text-muted">{description}</p> : null}
      </div>
      {actions ? <div className="flex flex-wrap items-center gap-2">{actions}</div> : null}
    </header>
  );
}

export function Skeleton({ className }: { className?: string }) {
  return <div aria-hidden="true" className={cx("animate-pulse-soft rounded-md bg-raised", className)} />;
}

export function Loading({ label = "Loading" }: { label?: string }) {
  return (
    <div role="status" className="flex items-center gap-2 p-4 text-sm text-muted">
      <Spinner /> {label}…
    </div>
  );
}

export function EmptyState({ title, children, action }: { title: string; children?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center gap-2 px-4 py-10 text-center">
      <p className="text-sm font-medium">{title}</p>
      {children ? <div className="max-w-[52ch] text-sm text-muted">{children}</div> : null}
      {action ? <div className="mt-2">{action}</div> : null}
    </div>
  );
}

export function ErrorState({ error, retry, title = "This could not be loaded" }: { error: unknown; retry?: () => void; title?: string }) {
  return (
    <div role="alert" className="flex flex-col items-start gap-2 rounded-lg border border-danger/30 bg-danger-soft p-4 text-sm">
      <p className="flex items-center gap-2 font-medium text-danger">
        <IconAlert /> {title}
      </p>
      <p className="text-muted wrap-anywhere">{describeError(error)}</p>
      {retry ? (
        <Button size="sm" onClick={retry}>
          Try again
        </Button>
      ) : null}
    </div>
  );
}

/** A note that something is not in the API yet. Never a stand-in for data. */
export function NotAvailable({ children }: { children: ReactNode }) {
  return (
    <p className="flex items-start gap-2 rounded-md border border-dashed border-line-strong px-3 py-2 text-xs text-faint">
      <span className="mt-px shrink-0 rounded-sm bg-raised px-1 text-2xs font-medium uppercase tracking-wide text-muted">
        Not available yet
      </span>
      <span className="min-w-0">{children}</span>
    </p>
  );
}

export function Progress({ value, max, label, tone = "accent" }: { value: number; max: number; label: string; tone?: "accent" | "ok" | "warn" }) {
  const pct = max > 0 ? Math.max(0, Math.min(100, (value / max) * 100)) : 0;
  const colour = tone === "ok" ? "bg-ok" : tone === "warn" ? "bg-warn" : "bg-accent";
  return (
    <div
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={max}
      aria-valuenow={value}
      className="h-1.5 w-full overflow-hidden rounded-full bg-raised"
    >
      <div className={cx("h-full rounded-full", colour)} style={{ width: `${pct}%` }} />
    </div>
  );
}

export function Stat({ label, value, hint, tone }: { label: ReactNode; value: ReactNode; hint?: ReactNode; tone?: "warn" | "danger" | "ok" }) {
  return (
    <div className="min-w-0">
      <p className="text-xs text-faint">{label}</p>
      <p
        className={cx(
          "mt-0.5 text-2xl font-semibold tracking-tight tnum",
          tone === "warn" && "text-warn",
          tone === "danger" && "text-danger",
          tone === "ok" && "text-ok",
        )}
      >
        {value}
      </p>
      {hint ? <p className="mt-0.5 text-xs text-muted">{hint}</p> : null}
    </div>
  );
}

export function DefList({ items }: { items: [label: string, value: ReactNode][] }) {
  return (
    <dl className="grid grid-cols-[minmax(6rem,auto)_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-sm">
      {items.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-faint">{k}</dt>
          <dd className="min-w-0 wrap-anywhere">{v}</dd>
        </div>
      ))}
    </dl>
  );
}
