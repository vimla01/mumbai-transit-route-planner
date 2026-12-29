// @vitest-environment jsdom

import { cleanup, createEvent, fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SearchPanel } from "./SearchPanel";
import type { Stop } from "../lib/api";

/* Tests for the station field's keyboard and ARIA wiring.
 *
 * WHY THIS FILE BREAKS THE "NO DOM TESTS" RULE
 * The rest of the frontend suite deliberately tests only pure logic, on the
 * grounds that the component layer is thin and the silent failures live in the
 * formatters. This component is the exception that proves it: ARIA attributes
 * and key handling ARE the feature, they are invisible to anyone using a
 * mouse, and no amount of testing combobox.ts can tell you whether the
 * component actually calls it.
 *
 * Only this file loads jsdom, via the pragma above. The pure-logic tests still
 * run with no DOM at all.
 */

// Prefix matches keep the feed's own order, so "da" lists these three in the
// order they appear here. CSMT never matches "da" and is the control.
const STOPS: Stop[] = [
  { id: "DADAR", name: "Dadar", lat: 19.018, lon: 72.843 },
  { id: "DADAR_WEST", name: "Dadar West", lat: 19.019, lon: 72.84 },
  { id: "DAHISAR", name: "Dahisar", lat: 19.25, lon: 72.859 },
  { id: "CSMT", name: "Csmt", lat: 18.94, lon: 72.835 },
];

function panel(over: Partial<Parameters<typeof SearchPanel>[0]> = {}) {
  return (
    <SearchPanel
      stops={STOPS}
      from={null}
      to={null}
      depart="09:00"
      day="weekday"
      maxTransferWalk={2000}
      picking={null}
      busy={false}
      onChangeEndpoint={vi.fn()}
      onPickOnMap={vi.fn()}
      onChangeDepart={vi.fn()}
      onChangeDay={vi.fn()}
      onChangeMaxTransferWalk={vi.fn()}
      onSwap={vi.fn()}
      onSubmit={vi.fn()}
      {...over}
    />
  );
}

function renderPanel(over: Partial<Parameters<typeof SearchPanel>[0]> = {}) {
  const onChangeEndpoint = vi.fn();
  const onSubmit = vi.fn();
  const { rerender } = render(
    <SearchPanel
      stops={STOPS}
      from={null}
      to={null}
      depart="09:00"
      day="weekday"
      maxTransferWalk={2000}
      picking={null}
      busy={false}
      onChangeEndpoint={onChangeEndpoint}
      onPickOnMap={vi.fn()}
      onChangeDepart={vi.fn()}
      onChangeDay={vi.fn()}
      onChangeMaxTransferWalk={vi.fn()}
      onSwap={vi.fn()}
      onSubmit={onSubmit}
      {...over}
    />,
  );
  // There are two station fields; "From" is the one under test throughout.
  const input = screen.getByRole("combobox", { name: /from/i });
  return { input, onChangeEndpoint, onSubmit, rerender };
}

/** The suggestion options for one field, in order.
 *
 * Scoped to the listbox on purpose: a bare getAllByRole("option") also matches
 * the native <option> elements inside the Day and walking-budget <select>s,
 * which is seven unrelated nodes and a very confusing test failure.
 */
function options(which: RegExp = /from station suggestions/i) {
  const list = screen.getByRole("listbox", { name: which });
  return within(list).queryAllByRole("option");
}

/** The option aria-activedescendant currently points at, or null. */
function activeOption(input: HTMLElement) {
  const id = input.getAttribute("aria-activedescendant");
  return id ? document.getElementById(id) : null;
}

afterEach(cleanup);

describe("the station combobox's markup", () => {
  it("is a combobox that starts collapsed", async () => {
    const { input } = renderPanel();
    expect(input.getAttribute("aria-expanded")).toBe("false");
    expect(input.getAttribute("aria-autocomplete")).toBe("list");
    // aria-controls must resolve even while collapsed, so the listbox element
    // is always in the DOM and merely hidden.
    const id = input.getAttribute("aria-controls");
    expect(id).toBeTruthy();
    expect(document.getElementById(id!)).not.toBeNull();
  });

  it("exposes matches as options in a listbox once typing starts", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");

    expect(input.getAttribute("aria-expanded")).toBe("true");
    expect(options().map((o) => o.textContent)).toEqual(["Dadar", "Dadar West", "Dahisar"]);
  });

  it("gives the two fields distinct option ids", async () => {
    const user = userEvent.setup();
    renderPanel();
    await user.type(screen.getByRole("combobox", { name: /from/i }), "da");
    await user.type(screen.getByRole("combobox", { name: /^to$/i }), "da");

    const ids = [...options(), ...options(/to station suggestions/i)].map((o) => o.id);
    expect(ids).toHaveLength(6);
    expect(new Set(ids).size).toBe(ids.length);
  });

  it("keeps the options out of the tab order", async () => {
    // A listbox option is not a button. If it were, Tab would walk through
    // every suggestion instead of leaving the field.
    const user = userEvent.setup();
    renderPanel();
    await user.type(screen.getByRole("combobox", { name: /from/i }), "da");
    for (const o of options()) {
      expect(o.tagName).toBe("LI");
      expect(o.getAttribute("tabindex")).toBeNull();
    }
  });
});

describe("keyboard navigation", () => {
  it("highlights the first match on ArrowDown and tracks it in aria-activedescendant", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");
    expect(input.getAttribute("aria-activedescendant")).toBeNull();

    await user.keyboard("{ArrowDown}");
    expect(activeOption(input)?.textContent).toBe("Dadar");
    expect(activeOption(input)?.getAttribute("aria-selected")).toBe("true");

    await user.keyboard("{ArrowDown}");
    expect(activeOption(input)?.textContent).toBe("Dadar West");
  });

  it("steps backwards onto the last match with ArrowUp", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");
    await user.keyboard("{ArrowUp}");
    expect(activeOption(input)?.textContent).toBe("Dahisar"); // the last one
  });

  it("marks exactly one option selected at a time", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");
    await user.keyboard("{ArrowDown}{ArrowDown}");
    const selected = options().filter((o) => o.getAttribute("aria-selected") === "true");
    expect(selected).toHaveLength(1);
  });

  it("commits the highlighted station on Enter", async () => {
    const user = userEvent.setup();
    const { input, onChangeEndpoint, onSubmit } = renderPanel();
    await user.type(input, "da");
    await user.keyboard("{ArrowDown}{ArrowDown}{Enter}");

    expect(onChangeEndpoint).toHaveBeenCalledWith("from", {
      value: "DADAR_WEST",
      label: "Dadar West",
    });
    // And it must NOT have submitted the form on the way past.
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it("submits the form when Enter is pressed with nothing highlighted", async () => {
    // The regression this guards: swallowing Enter unconditionally would mean
    // a keyboard user types a station, presses Enter, and nothing happens.
    const user = userEvent.setup();
    const { input, onSubmit } = renderPanel({
      from: { value: "DADAR", label: "Dadar" },
      to: { value: "CSMT", label: "Csmt" },
    });
    await user.click(input);
    await user.keyboard("{Enter}");
    expect(onSubmit).toHaveBeenCalled();
  });

  it("closes the listbox on Escape without choosing anything", async () => {
    const user = userEvent.setup();
    const { input, onChangeEndpoint } = renderPanel();
    await user.type(input, "da");
    await user.keyboard("{ArrowDown}{Escape}");

    expect(input.getAttribute("aria-expanded")).toBe("false");
    // Gone from the accessibility tree entirely, not merely emptied: the
    // element stays in the DOM so aria-controls resolves, but `hidden` keeps
    // a screen reader from finding a stale list of stations in it.
    expect(screen.queryByRole("listbox", { name: /from station suggestions/i })).toBeNull();
    expect(onChangeEndpoint).not.toHaveBeenCalledWith("from", expect.objectContaining({ value: "DADAR" }));
  });

  it("does not open a listbox when nothing matches", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "zzz");
    expect(input.getAttribute("aria-expanded")).toBe("false");
    await user.keyboard("{ArrowDown}");
    expect(input.getAttribute("aria-expanded")).toBe("false");
  });

  it("drops the highlight when further typing shortens the list past it", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");
    await user.keyboard("{ArrowDown}{ArrowDown}{ArrowDown}"); // Dahisar, index 2
    expect(activeOption(input)?.textContent).toBe("Dahisar");

    // "dad" leaves only Dadar and Dadar West, so index 2 no longer exists.
    // Carrying it over would aim Enter at a station nobody looked at.
    await user.type(input, "d");
    expect(options()).toHaveLength(2);
    expect(input.getAttribute("aria-activedescendant")).toBeNull();
  });
});

describe("pointer use still works", () => {
  it("commits a station when its option is clicked", async () => {
    const user = userEvent.setup();
    const { input, onChangeEndpoint } = renderPanel();
    await user.type(input, "da");
    await user.click(within(screen.getByRole("listbox", { name: /from station suggestions/i }))
      .getByRole("option", { name: "Dahisar" }));
    expect(onChangeEndpoint).toHaveBeenCalledWith("from", {
      value: "DAHISAR",
      label: "Dahisar",
    });
  });
});

describe("announcements", () => {
  it("reports how many stations matched", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");
    expect(screen.getAllByRole("status").map((n) => n.textContent)).toContain("3 stations");
  });

  it("uses the singular for one match", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "csmt");
    expect(screen.getAllByRole("status").map((n) => n.textContent)).toContain("1 station");
  });
});

describe("the event contract", () => {
  // These assert on the event itself because the consequences are invisible
  // to jsdom: it does not scroll, and it does not do implicit form submission.
  // A component that computed the right answer and then ignored it would look
  // perfect in every other test here.
  function press(input: HTMLElement, key: string) {
    const ev = createEvent.keyDown(input, { key });
    fireEvent(input, ev);
    return ev;
  }

  it("swallows the navigation keys so the page does not scroll", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");
    for (const key of ["ArrowDown", "ArrowUp", "Home", "End"]) {
      expect(press(input, key).defaultPrevented).toBe(true);
    }
  });

  it("swallows Enter only when it is choosing a station", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");

    // Nothing highlighted: Enter belongs to the form.
    expect(press(input, "Enter").defaultPrevented).toBe(false);

    await user.keyboard("{ArrowDown}");
    expect(press(input, "Enter").defaultPrevented).toBe(true);
  });

  it("never swallows Tab", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");
    await user.keyboard("{ArrowDown}");
    expect(press(input, "Tab").defaultPrevented).toBe(false);
  });

  it("swallows Escape only while the list is open", async () => {
    const user = userEvent.setup();
    const { input } = renderPanel();
    await user.type(input, "da");
    expect(press(input, "Escape").defaultPrevented).toBe(true);
    expect(press(input, "Escape").defaultPrevented).toBe(false);
  });
});

describe("when the station list itself changes", () => {
  it("drops a highlight that the new list no longer has", async () => {
    // Typing already resets the highlight, so this is the path that
    // reconcile() is really for: the stops prop arriving or changing while a
    // list is open. Without it, aria-activedescendant points at an option id
    // that is no longer rendered, and Enter aims at nothing.
    const user = userEvent.setup();
    const { input, rerender } = renderPanel();
    await user.type(input, "da");
    await user.keyboard("{End}");
    expect(activeOption(input)?.textContent).toBe("Dahisar");

    rerender(panel({ stops: STOPS.slice(0, 1) }));

    expect(options()).toHaveLength(1);
    expect(input.getAttribute("aria-activedescendant")).toBeNull();
  });
});

describe("reconcile is driven by the matches, not the whole feed", () => {
  it("drops the highlight when the MATCHES shrink, even though the feed does not", async () => {
    // The distinguishing case. Four stations either way, so a reconcile keyed
    // on the feed length sees nothing change and leaves the highlight on an
    // option that is no longer rendered. Only the match count moves.
    const user = userEvent.setup();
    const { input, rerender } = renderPanel();
    await user.type(input, "da");
    await user.keyboard("{End}");
    expect(options()).toHaveLength(3);
    expect(activeOption(input)?.textContent).toBe("Dahisar");

    rerender(
      panel({
        stops: [
          { id: "DADAR", name: "Dadar", lat: 19.018, lon: 72.843 },
          { id: "DADAR_WEST", name: "Dadar West", lat: 19.019, lon: 72.84 },
          { id: "CSMT", name: "Csmt", lat: 18.94, lon: 72.835 },
          { id: "KURLA", name: "Kurla", lat: 19.065, lon: 72.879 },
        ],
      }),
    );

    expect(options()).toHaveLength(2);
    expect(input.getAttribute("aria-activedescendant")).toBeNull();
  });
});
