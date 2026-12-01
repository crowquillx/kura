import { coverSpec } from "../lib/cover";
import { cx } from "../lib/format";

export interface CoverProps {
  aid: number | null;
  id: number;
  title: string;
  /** A real image, once the API has artwork. It replaces the generated cover. */
  src?: string | undefined;
  className?: string;
}

/**
 * A poster. Until the API serves artwork this is the title's initials on a
 * colour derived from the AniDB ID; pass `src` to show an image instead.
 */
export function Cover({ aid, id, title, src, className }: CoverProps) {
  const base = cx("relative aspect-[2/3] w-full overflow-hidden rounded-md", className);
  if (src) {
    return <img src={src} alt="" loading="lazy" decoding="async" className={cx(base, "bg-raised object-cover")} />;
  }
  const { initials, hue } = coverSpec(aid, id, title);
  return (
    <div
      aria-hidden="true"
      data-cover-hue={hue}
      className={cx(base, "@container flex items-center justify-center")}
      style={{ backgroundColor: `hsl(${hue} 38% 30%)` }}
    >
      <span
        className="absolute inset-x-0 top-0 h-1/2"
        style={{ backgroundColor: `hsl(${(hue + 24) % 360} 42% 38%)`, clipPath: "polygon(0 0, 100% 0, 100% 55%, 0 100%)" }}
      />
      <span className="relative text-[clamp(1rem,28cqi,2.75rem)] font-semibold tracking-tight text-white/90">{initials}</span>
    </div>
  );
}
