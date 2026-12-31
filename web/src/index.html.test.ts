import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

/* Tests for the app shell's document head.
 *
 * Read as bytes, outside jsdom, for the same reason index.css.test.ts is:
 * these are claims about the file that ships, and Vite copies index.html
 * through to dist unchanged. Nothing in the component suite can see them.
 */

const html = readFileSync(fileURLToPath(new URL("../index.html", import.meta.url)), "utf8");

describe("what the browser tells third parties", () => {
  it("sends only the origin to the tile servers", () => {
    // Map tiles come from tile.openstreetmap.org and carry a Referer. The app
    // holds no state in its URL today, so this is pre-emptive -- but adding
    // shareable links later would otherwise leak from/to coordinates to a
    // third party on every tile, silently and immediately.
    expect(html).toMatch(
      /<meta\s+name="referrer"\s+content="strict-origin-when-cross-origin"\s*\/?>/,
    );
  });

  it("does not suppress the referrer entirely", () => {
    // OSM's Tile Usage Policy requires web clients to send a valid Referer,
    // so `no-referrer` would be a policy violation rather than a hardening.
    expect(html).not.toMatch(/content="no-referrer"/);
  });
});

describe("the app shell", () => {
  it("links the manifest, so the app stays installable", () => {
    expect(html).toMatch(/rel="manifest"\s+href="\/manifest\.webmanifest"/);
  });

  it("paints under a notch without putting controls beneath one", () => {
    // viewport-fit=cover is half the fix; the CSS env(safe-area-inset-*)
    // rules are the other half and are useless without it.
    expect(html).toMatch(/viewport-fit=cover/);
  });
});
