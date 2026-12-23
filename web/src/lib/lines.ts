/** Colours for the suburban lines.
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
};

export const LINE_NAMES: Record<string, string> = {
  W: "Western",
  C: "Central",
  H: "Harbour",
  T: "Trans-Harbour",
  U: "Nerul–Uran",
};

export const WALK_COLOUR = "#5b6472";

export function lineColour(line?: string): string {
  return (line && LINE_COLOURS[line]) || "#444c56";
}

export function lineName(line?: string): string {
  return (line && LINE_NAMES[line]) || line || "";
}
