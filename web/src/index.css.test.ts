import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

/* Tests for load-bearing rules in the real stylesheet.
 *
 * WHY A TEST FOR CSS AT ALL
 * The component tests run under jsdom, which applies no stylesheets. So every
 * assertion about `hidden` leg lists in JourneyList.test.tsx passes against a
 * DOM where `hidden` is honoured for free -- while the shipped page, which
 * does apply CSS, could render all of them at once. These two files together
 * cover the claim; neither does on its own.
 *
 * This file deliberately does NOT load jsdom: it reads bytes. It is the same
 * technique as sw.test.ts, and it only works outside jsdom, where
 * import.meta.url is still a file: URL.
 */

const css = readFileSync(fileURLToPath(new URL("./index.css", import.meta.url)), "utf8");

describe("the guard that makes the `hidden` attribute work", () => {
  it("is still needed, because .legs declares its own display", () => {
    // The premise. If this stops matching, re-read the file before deleting
    // the guard -- other rules may have taken over the same job.
    expect(css).toMatch(/\.legs\s*\{[^}]*display:\s*flex/);
  });

  it("overrides author display rules for [hidden]", () => {
    // `hidden` hides via a UA rule of `display: none`, and ANY author
    // `display` declaration outranks it. Without `!important` the attribute
    // is decorative: JourneyList's collapsed leg lists would all be visible,
    // and so would the combobox listbox if a display rule were ever added to
    // `.suggestions`.
    expect(css).toMatch(/\[hidden\]\s*\{\s*display:\s*none\s*!important/);
  });
});

describe("the screen-reader-only helper", () => {
  it("hides visually without leaving the accessibility tree", () => {
    const rule = css.match(/\.sr-only\s*\{[^}]*\}/)?.[0] ?? "";
    expect(rule).toBeTruthy();
    // display:none and visibility:hidden both remove the element from the
    // accessibility tree, which defeats the entire purpose of the class --
    // the live regions announcing result counts would go silent.
    expect(rule).not.toMatch(/display:\s*none/);
    expect(rule).not.toMatch(/visibility:\s*hidden/);
    expect(rule).toMatch(/clip-path|clip:/);
  });
});

describe("focus visibility", () => {
  it("gives keyboard focus a visible outline", () => {
    // The journey card's button has no border of its own any more, so this
    // rule is the only thing showing a keyboard user where they are.
    expect(css).toMatch(/button:focus-visible/);
    expect(css).toMatch(/:focus-visible\s*\{[^}]*outline:\s*2px\s+solid/);
  });
});
