import { describe, expect, it } from "vitest";
import { searchStatus } from "./status";

describe("searchStatus", () => {
  it("says nothing before the first search", () => {
    // The page opens with no journeys and no note. Announcing anything here
    // would be announcing the initial state to someone who just arrived.
    expect(searchStatus(false, 0, null)).toBe("");
  });

  it("announces that a search is running", () => {
    expect(searchStatus(true, 0, null)).toBe("Searching");
  });

  it("prefers 'Searching' over stale results while busy", () => {
    // Results from the PREVIOUS search are still in state during a new one.
    // Re-announcing them would say the wrong thing at the wrong moment.
    expect(searchStatus(true, 3, "a note")).toBe("Searching");
  });

  it("announces the count, pluralised", () => {
    expect(searchStatus(false, 1, null)).toBe("1 journey found");
    expect(searchStatus(false, 4, null)).toBe("4 journeys found");
  });

  it("announces the note when there are no journeys", () => {
    // The bug this file exists for: this used to be the empty string, so a
    // failed search was audibly identical to nothing happening.
    expect(searchStatus(false, 0, "no journey found; try a later departure")).toBe(
      "no journey found; try a later departure",
    );
  });

  it("puts the count first when a note comes with results", () => {
    // The walking-budget note arrives WITH journeys, explaining why they
    // break the budget. The count is the answer; the note is the caveat.
    expect(searchStatus(false, 2, "every journey needs a longer walk")).toBe(
      "2 journeys found. every journey needs a longer walk",
    );
  });
});
