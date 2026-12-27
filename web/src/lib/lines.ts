/** Colours for the suburban and metro lines.
 *
 * Chosen to stay distinguishable against the muted OSM basemap and from each
 * other, including for the commonest forms of colour blindness: the pairs that
 * matter most (Western against Central, Harbour against Trans-Harbour) differ
 * in lightness as well as hue, so they remain separable in greyscale.
 */
export const LINE_COLOURS: Record<string, string> = {
  W: "#d1495b", // Western
  C: "#2e5eaa", // Central
  H: "#16887a", // Harbour
  T: "#8456c4", // Trans-Harbour
  U: "#b07d14", // Nerul–Uran

  // Metro (Phase 8). These are deliberately LIGHTER than every suburban
  // colour rather than merely different in hue: the lowest greyscale contrast
  // between any metro colour and any suburban one is 1.32, so mode stays
  // readable even where hue does not survive. Within the metro set the hues
  // are far apart (blue / aqua / amber), which is what separates the three
  // lines from each other.
  MM1WD: "#4ea3e0", // Line 1 (Versova–Ghatkopar)
  MM3WD: "#3fc1c9", // Line 3 (Aqua)
  MMAD: "#e0962f", // Lines 7 & 2A
};

export const LINE_NAMES: Record<string, string> = {
  W: "Western",
  C: "Central",
  H: "Harbour",
  T: "Trans-Harbour",
  U: "Nerul–Uran",
  MM1WD: "Metro 1",
  MM3WD: "Metro 3",
  MMAD: "Metro 7 / 2A",
};

export const WALK_COLOUR = "#5b6472";

export function lineColour(line?: string): string {
  return (line && LINE_COLOURS[line]) || "#444c56";
}

export function lineName(line?: string): string {
  return (line && LINE_NAMES[line]) || line || "";
}

/** Text colour that stays legible on a given badge background.
 *
 * WHY COMPUTED RATHER THAN HARDCODED: the badge used to force white, which was
 * fine while every line colour was dark. The metro colours are light by
 * design, and white on them falls to a contrast ratio of about 2.2 — below the
 * 4.5 WCAG AA needs for small text. Picking whichever of black or white
 * actually contrasts more keeps every badge readable, including any line added
 * later, instead of making legibility depend on remembering this. It also
 * fixes Nerul-Uran, which was 3.63 against forced white and is 5.09 on dark.
 *
 * Western (4.36) and Harbour (4.34) still fall just short of 4.5 either way --
 * that is a property of those two colours, not of this rule, and changing
 * established line colours is a separate decision.
 */
export function textOn(background: string): string {
  const dark = "#10141a";
  const light = "#ffffff";
  return contrast(background, dark) >= contrast(background, light) ? dark : light;
}

/** WCAG contrast ratio between two #rrggbb colours, from 1 to 21. */
function contrast(a: string, b: string): number {
  const la = relativeLuminance(a);
  const lb = relativeLuminance(b);
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}

/** WCAG relative luminance of a #rrggbb colour. */
function relativeLuminance(hex: string): number {
  const channel = (offset: number) => {
    const c = parseInt(hex.slice(offset, offset + 2), 16) / 255;
    return c <= 0.03928 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * channel(1) + 0.7152 * channel(3) + 0.0722 * channel(5);
}
