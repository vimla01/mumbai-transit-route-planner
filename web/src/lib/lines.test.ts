import { describe, expect, it } from "vitest";
import { LINE_COLOURS, LINE_NAMES, lineColour, lineName, textOn } from "./lines";

/* `textOn` picks the badge text colour by computing WCAG contrast. Its
 * contrast helper is private, so these tests reimplement the formula from the
 * published definition rather than importing it -- the same tactic the engine
 * uses with TD-Dijkstra against RAPTOR. A test that called the same function
 * would agree with a wrong implementation.
 *
 * https://www.w3.org/TR/WCAG21/#dfn-relative-luminance
 */
function luminance(hex: string): number {
  const channel = (offset: number) => {
    const c = parseInt(hex.slice(offset, offset + 2), 16) / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * channel(1) + 0.7152 * channel(3) + 0.0722 * channel(5);
}

function ratio(a: string, b: string): number {
  const [la, lb] = [luminance(a), luminance(b)];
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05);
}

const DARK = "#10141a";
const WHITE = "#ffffff";
const ALL = Object.values(LINE_COLOURS);

describe("lineColour", () => {
  it("returns the colour for a known line", () => {
    expect(lineColour("W")).toBe("#d1495b");
    expect(lineColour("MM3WD")).toBe("#3fc1c9");
  });

  it("falls back to a neutral for an unknown or missing line", () => {
    // A walking leg has no line, and a feed could gain a route before the
    // frontend knows its colour. Neither should render as transparent.
    expect(lineColour("ZZZ")).toBe("#444c56");
    expect(lineColour(undefined)).toBe("#444c56");
    expect(lineColour("")).toBe("#444c56");
  });
});

describe("lineName", () => {
  it("names the lines it knows", () => {
    expect(lineName("U")).toBe("Nerul–Uran");
    expect(lineName("MMAD")).toBe("Metro 7 / 2A");
  });

  it("shows an unknown code rather than nothing", () => {
    // Better a raw "ZZZ" in the UI than a blank badge that looks broken.
    expect(lineName("ZZZ")).toBe("ZZZ");
  });

  it("is empty when there is no line at all", () => {
    expect(lineName(undefined)).toBe("");
  });

  it("names every colour it defines", () => {
    // A line with a colour and no name renders a coloured blank.
    for (const code of Object.keys(LINE_COLOURS)) {
      expect(LINE_NAMES[code], `${code} has a colour but no name`).toBeTruthy();
    }
  });
});

describe("textOn", () => {
  it("picks whichever of dark or white actually contrasts more", () => {
    for (const bg of ALL) {
      const better = ratio(bg, DARK) >= ratio(bg, WHITE) ? DARK : WHITE;
      expect(textOn(bg), `wrong text colour on ${bg}`).toBe(better);
    }
  });

  it("chooses dark on the light metro colours", () => {
    // This is the bug the function was written for: the badge forced white,
    // and white on the metro colours is 2.2 to 2.8 -- unreadable.
    for (const code of ["MM1WD", "MM3WD", "MMAD"]) {
      expect(textOn(LINE_COLOURS[code])).toBe(DARK);
    }
  });

  it("chooses white on the dark suburban colours", () => {
    for (const code of ["W", "C", "H", "T"]) {
      expect(textOn(LINE_COLOURS[code])).toBe(WHITE);
    }
  });

  it("fixes Nerul–Uran, which was 3.63 on forced white", () => {
    const u = LINE_COLOURS["U"];
    expect(ratio(u, WHITE)).toBeCloseTo(3.63, 2);
    expect(ratio(u, DARK)).toBeCloseTo(5.09, 2);
    expect(textOn(u)).toBe(DARK);
  });

  it("never does worse than forcing white, which is what it replaced", () => {
    for (const bg of ALL) {
      expect(ratio(bg, textOn(bg))).toBeGreaterThanOrEqual(ratio(bg, WHITE) - 1e-9);
    }
  });

  it("handles the extremes without inverting", () => {
    expect(textOn("#000000")).toBe(WHITE);
    expect(textOn("#ffffff")).toBe(DARK);
  });
});

describe("the contrast the palette actually achieves", () => {
  it("clears WCAG AA on every line except the two the comment names", () => {
    // The docstring on textOn claims Western and Harbour fall just short of
    // 4.5 and that this is a property of those colours, not of the rule. If a
    // THIRD line ever falls short, that claim has quietly become wrong.
    const short = ALL.filter((bg) => ratio(bg, textOn(bg)) < 4.5);
    expect(short.sort()).toEqual([LINE_COLOURS["H"], LINE_COLOURS["W"]].sort());
  });

  it("pins the two known shortfalls so they cannot drift further", () => {
    expect(ratio(LINE_COLOURS["W"], textOn(LINE_COLOURS["W"]))).toBeCloseTo(4.36, 2);
    expect(ratio(LINE_COLOURS["H"], textOn(LINE_COLOURS["H"]))).toBeCloseTo(4.34, 2);
  });

  it("clears the 3:1 AA threshold for large text everywhere", () => {
    // Even the two shortfalls are comfortably above the large-text bar, which
    // is what the line badges actually are.
    for (const bg of ALL) {
      expect(ratio(bg, textOn(bg)), `${bg} is illegible`).toBeGreaterThanOrEqual(3);
    }
  });

  it("keeps every line colour distinct", () => {
    expect(new Set(ALL).size).toBe(ALL.length);
  });
});
