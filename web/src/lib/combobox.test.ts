import { describe, expect, it } from "vitest";
import { CLOSED, onKey, optionId, reconcile } from "./combobox";
import type { ComboboxState } from "./combobox";

/* Tests for the station combobox's keyboard rules.
 *
 * These matter because nothing else checks them. A mouse user never presses
 * these keys, so every one of these behaviours can be broken without a single
 * visible symptom -- which is the same argument that put the GTFS clock and
 * the contrast rule under test.
 */

const open = (active: number): ComboboxState => ({ open: true, active });

describe("opening the listbox", () => {
  it("opens at the first option on ArrowDown", () => {
    const r = onKey("ArrowDown", CLOSED, 5);
    expect(r.state).toEqual(open(0));
    expect(r.preventDefault).toBe(true);
  });

  it("opens at the last option on ArrowUp", () => {
    // Opening upwards onto the last entry is the point of ArrowUp-from-closed.
    // Landing on the first would make it a slower ArrowDown.
    expect(onKey("ArrowUp", CLOSED, 5).state).toEqual(open(4));
  });

  it("opens at the top rather than where it was last left", () => {
    // The list is rebuilt from what has been typed, so a remembered index
    // would point at a different station than the one it highlighted before.
    expect(onKey("ArrowDown", { open: false, active: 3 }, 5).state).toEqual(open(0));
  });

  it("will not open on an empty list", () => {
    // An empty popup announces "0 options" and shows an empty box.
    for (const key of ["ArrowDown", "ArrowUp", "Home", "End"]) {
      const r = onKey(key, CLOSED, 0);
      expect(r.state).toEqual(CLOSED);
      expect(r.preventDefault).toBe(false);
    }
  });
});

describe("moving through the options", () => {
  it("steps down and up", () => {
    expect(onKey("ArrowDown", open(1), 5).state).toEqual(open(2));
    expect(onKey("ArrowUp", open(3), 5).state).toEqual(open(2));
  });

  it("wraps at both ends", () => {
    expect(onKey("ArrowDown", open(4), 5).state).toEqual(open(0));
    expect(onKey("ArrowUp", open(0), 5).state).toEqual(open(4));
  });

  it("wraps from nothing-active to the ends", () => {
    // active -1 is "open but nothing highlighted", which happens after typing.
    expect(onKey("ArrowDown", open(-1), 5).state).toEqual(open(0));
    expect(onKey("ArrowUp", open(-1), 5).state).toEqual(open(4));
  });

  it("jumps to the ends with Home and End", () => {
    expect(onKey("Home", open(3), 5).state).toEqual(open(0));
    expect(onKey("End", open(1), 5).state).toEqual(open(4));
  });

  it("ignores Home and End while closed", () => {
    expect(onKey("Home", CLOSED, 5)).toEqual({
      state: CLOSED,
      select: false,
      preventDefault: false,
    });
  });

  it("prevents the default on every navigation key, so the page does not scroll", () => {
    for (const key of ["ArrowDown", "ArrowUp", "Home", "End"]) {
      expect(onKey(key, open(1), 5).preventDefault).toBe(true);
    }
  });

  it("handles a single-option list without moving anywhere", () => {
    expect(onKey("ArrowDown", open(0), 1).state).toEqual(open(0));
    expect(onKey("ArrowUp", open(0), 1).state).toEqual(open(0));
  });
});

describe("Enter", () => {
  it("selects the active option and closes", () => {
    const r = onKey("Enter", open(2), 5);
    expect(r.select).toBe(true);
    expect(r.state).toEqual(CLOSED);
    expect(r.preventDefault).toBe(true);
  });

  it("falls through to the form when nothing is active", () => {
    // THE IMPORTANT ONE: swallowing Enter here would mean typing a station
    // and pressing Enter silently does nothing instead of searching.
    for (const state of [CLOSED, open(-1)]) {
      const r = onKey("Enter", state, 5);
      expect(r.select).toBe(false);
      expect(r.preventDefault).toBe(false);
    }
  });

  it("falls through when the list is empty, even if somehow open", () => {
    const r = onKey("Enter", open(0), 0);
    expect(r.select).toBe(false);
    expect(r.preventDefault).toBe(false);
  });
});

describe("dismissing", () => {
  it("closes on Escape and swallows the key", () => {
    const r = onKey("Escape", open(2), 5);
    expect(r.state).toEqual(CLOSED);
    expect(r.select).toBe(false);
    expect(r.preventDefault).toBe(true);
  });

  it("lets Escape through when there is no popup to dismiss", () => {
    // Some browsers clear a text input on Escape; with nothing open, that is
    // a reasonable thing to allow.
    expect(onKey("Escape", CLOSED, 5).preventDefault).toBe(false);
  });

  it("closes on Tab but never blocks it", () => {
    const r = onKey("Tab", open(2), 5);
    expect(r.state).toEqual(CLOSED);
    expect(r.preventDefault).toBe(false);
    expect(r.select).toBe(false);
  });
});

describe("keys it does not handle", () => {
  it("leaves ordinary typing alone", () => {
    for (const key of ["a", "Z", "1", " ", "Backspace", "ArrowLeft", "ArrowRight", "PageDown"]) {
      const state = open(2);
      const r = onKey(key, state, 5);
      expect(r.state).toBe(state);
      expect(r.select).toBe(false);
      expect(r.preventDefault).toBe(false);
    }
  });
});

describe("reconcile", () => {
  it("drops the highlight when the list shrinks past it", () => {
    // Typing narrows the list under the cursor. Keeping the index would move
    // the highlight onto a different station without the user doing anything,
    // and Enter would then commit something they never looked at.
    expect(reconcile(open(4), 2)).toEqual(open(-1));
  });

  it("keeps a highlight that is still in range", () => {
    const state = open(1);
    expect(reconcile(state, 5)).toBe(state);
  });

  it("clears the highlight when every option disappears", () => {
    expect(reconcile(open(2), 0)).toEqual({ open: true, active: -1 });
  });

  it("leaves a closed combobox alone", () => {
    expect(reconcile(CLOSED, 0)).toBe(CLOSED);
  });

  it("treats the last valid index as in range", () => {
    // Off-by-one guard: with 3 options, index 2 is fine and 3 is not.
    expect(reconcile(open(2), 3)).toEqual(open(2));
    expect(reconcile(open(3), 3)).toEqual(open(-1));
  });
});

describe("optionId", () => {
  it("is unique per field and per index", () => {
    expect(optionId("from", 0)).toBe("from-option-0");
    expect(optionId("to", 0)).not.toBe(optionId("from", 0));
    expect(optionId("from", 1)).not.toBe(optionId("from", 0));
  });
});
