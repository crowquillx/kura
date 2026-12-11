import { useState } from "react";
import { coverSpec } from "../lib/cover";
import { cx } from "../lib/format";

export interface CoverProps {
  aid: number | null;
  id: number;
  title: string;
  /** A real image. It replaces the generated cover unless it is null or fails to load. */
  src?: string | null | undefined;
  className?: string;
}

/**
 * A poster. Without artwork this is the title's initials on a colour derived
 * from the AniDB ID; pass `src` to show an image instead. The generated cover
 * comes back when the image does not load (the API answers 404 until the
 * poster is cached).
 */
export function Cover({ aid, id, title, src, className }: CoverProps) {
  const base = cx("relative aspect-[2/3] w-full overflow-hidden rounded-md", className);
  const [failed, setFailed] = useState<string | null>(null);
  if (src && failed !== src) {
    return <img src={src} alt="" loading="lazy" decoding="async" onError={() => setFailed(src)} className={cx(base, "bg-raised object-cover")} />;
  }
  const { initials, hue } = coverSpec(aid, id, title);
  return (
    <div
      aria-hidden="true"
      data-cover-hue={hue}
      className={cx(base, "@container flex items-center justify-center")}
      style={{ background: `linear-gradient(165deg, hsl(${hue} 38% 29%), hsl(${hue + 32} 66% 73%) 68%, hsl(${hue} 40% 24%))` }}
    >
      <svg className="absolute inset-0 size-full" viewBox="0 0 200 300" preserveAspectRatio="xMidYMid slice">
        <circle cx={55 + hue % 95} cy="152" r="40" fill="#fff3d5" opacity=".85" />
        <g fill={`hsl(${hue} 36% 15%)`} transform={hue % 2 ? "translate(200) scale(-1 1)" : undefined}>
          <path opacity=".42" d="M0 148 48 178 74 170 135 205 200 139V300H0Z" />
          <path opacity=".7" d="M0 212 45 191 98 222 126 200 149 194 200 156V300H0Z" />
          <path d="M0 190 45 216 88 224 135 246 200 214V300H0Z" />
        </g>
      </svg>
      <span className="absolute top-[15%] text-[clamp(1rem,26cqi,2.75rem)] font-semibold tracking-tight text-white">{initials}</span>
    </div>
  );
}
