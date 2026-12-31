// @vitest-environment jsdom

import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { JourneyList } from "./JourneyList";
import type { Journey, Leg } from "../lib/api";

/* Tests for the journey card's structure and what it announces.
 *
 * WHY THIS FILE EXISTS
 * The same reason SearchPanel.test.tsx does: the defects here are invisible
 * to anyone looking at the screen. The leg list used to render INSIDE the
 * `<button>`, which looked perfect and was three bugs -- invalid HTML, a
 * 232-character accessible name, and a disclosure whose clicks fired the
 * card's onSelect. Nothing but a test that inspects the tree can hold that
 * shut, because every one of those renders identically.
 */

function ride(over: Partial<Leg> = {}): Leg {
  return {
    kind: "ride",
    from: { stop_id: "ANDHERI" },
    to: { stop_id: "DADAR" },
    depart: "09:00:00",
    arrive: "09:25:00",
    seconds: 1500,
    line: "W",
    service_class: "fast",
    mode: "suburban",
    ...over,
  } as Leg;
}

// Two journeys so the Pareto labelling has something to choose between: the
// first is quicker, the second has fewer changes. One journey alone is
// labelled neither, which is its own test below.
const JOURNEYS: Journey[] = [
  {
    depart: "09:00:00",
    arrive: "09:48:00",
    seconds: 2880,
    transfers: 1,
    trips: 2,
    walk_seconds: 300,
    legs: [
      ride({ train_number: "12345", intermediate: ["BANDRA", "MAHIM", "MATUNGA_ROAD"] } as Partial<Leg>),
      ride({
        from: { stop_id: "DADAR" },
        to: { stop_id: "CSMT" },
        depart: "09:30:00",
        arrive: "09:48:00",
        seconds: 1080,
        line: "C",
        intermediate: ["BYCULLA"],
      } as Partial<Leg>),
    ],
  },
  {
    depart: "09:05:00",
    arrive: "09:55:00",
    seconds: 3000,
    transfers: 0,
    trips: 1,
    walk_seconds: 0,
    legs: [ride({ to: { stop_id: "CSMT" }, arrive: "09:55:00", seconds: 3000 } as Partial<Leg>)],
  },
];

function list(selected = 0, onSelect = vi.fn(), journeys = JOURNEYS) {
  render(<JourneyList journeys={journeys} selected={selected} onSelect={onSelect} />);
  return onSelect;
}

afterEach(cleanup);

describe("journey card structure", () => {
  it("puts no interactive content inside the select button", () => {
    list(0);
    for (const button of screen.getAllByRole("button")) {
      // A <button> may contain phrasing content only. <details>/<summary> is
      // interactive content and <ol> is flow content; both are forbidden, and
      // a nested interactive control is a WCAG 4.1.2 failure besides.
      expect(button.querySelectorAll("details").length).toBe(0);
      expect(button.querySelectorAll("summary").length).toBe(0);
      expect(button.querySelectorAll("ol, ul, li").length).toBe(0);
      expect(button.querySelectorAll("button, a, input, select, textarea").length).toBe(0);
    }
  });

  // `name` here is the accessible name: what a screen reader reads when the
  // control takes focus. Testing Library computes it with the same algorithm
  // a browser uses, so these assertions are about the real announcement and
  // not about the DOM text. A plain string must match the WHOLE name; a
  // regular expression may match part of it.
  it("announces the journey summary, not the whole itinerary", () => {
    list(0);
    // The exact and entire name, because every part of it is a decision: the
    // times are separated from the duration, the meta items from each other,
    // and the legs are absent. 49 characters, where it was once 232.
    expect(
      screen.getByRole("button", {
        name: "09:00 → 09:48 48 min Fastest 1 change 5 min walking",
      }),
    ).toBeTruthy();
  });

  it("keeps the intermediate stations out of the button's name", () => {
    list(0);
    // These are in the expanded list, which is a sibling. If either ever
    // reaches a button's name again, the leg list has moved back inside it.
    expect(screen.queryByRole("button", { name: /Bandra/ })).toBeNull();
    expect(screen.queryByRole("button", { name: /stops on the way/ })).toBeNull();
  });

  it("separates the numbers it reads out", () => {
    list(0);
    // Guards the `{" "}` separators. Without them the name reads "09:4848 min"
    // and "Fastest1 change5 min walking" -- correct on screen, wrong aloud.
    expect(screen.getByRole("button", { name: /09:48 48 min/ })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Fastest 1 change/ })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /\d{3,} min/ })).toBeNull();
  });
});

describe("expanding a journey", () => {
  it("marks the selected card as current and expanded", () => {
    list(1);
    const [first, second] = screen.getAllByRole("button");
    expect(first.getAttribute("aria-expanded")).toBe("false");
    expect(second.getAttribute("aria-expanded")).toBe("true");
    expect(second.getAttribute("aria-current")).toBe("true");
  });

  it("points aria-controls at a list that is really there", () => {
    list(0);
    const button = screen.getAllByRole("button")[0];
    const id = button.getAttribute("aria-controls");
    expect(id).toBeTruthy();
    const target = document.getElementById(id!);
    // aria-controls naming an element that does not exist is worse than no
    // aria-controls, so the list stays mounted and is hidden instead.
    expect(target).not.toBeNull();
    expect((target as HTMLElement).hidden).toBe(false);
  });

  it("hides the legs of every journey but the selected one", () => {
    list(0);
    const lists = document.querySelectorAll("ol.legs");
    expect(lists.length).toBe(2);
    expect((lists[0] as HTMLElement).hidden).toBe(false);
    expect((lists[1] as HTMLElement).hidden).toBe(true);
  });

  it("keeps a hidden leg list out of the accessibility tree", () => {
    list(0);
    // getAllByRole ignores hidden subtrees, so this counts only what a screen
    // reader would reach: the selected journey's two legs.
    expect(screen.getAllByRole("listitem").filter((li) => li.closest("ol.legs"))).toHaveLength(2);
  });

  it("selects a journey when its button is clicked", async () => {
    const onSelect = list(0);
    await userEvent.click(screen.getAllByRole("button")[1]);
    expect(onSelect).toHaveBeenCalledWith(1);
  });

  it("does not re-select the journey when a stop list is expanded", async () => {
    const onSelect = list(0);
    const summary = screen.getAllByText(/stops? on the way/)[0];
    expect(summary.closest("button")).toBeNull();
    await userEvent.click(summary);
    // The bug this holds shut: when the disclosure sat inside the button, its
    // clicks bubbled and every expansion fired the card's handler.
    expect(onSelect).not.toHaveBeenCalled();
  });
});

describe("the Pareto labels", () => {
  it("names the two ends of the trade-off", () => {
    list(0);
    const buttons = screen.getAllByRole("button");
    expect(within(buttons[0]).getByText("Fastest")).toBeTruthy();
    expect(within(buttons[1]).getByText("Fewest changes")).toBeTruthy();
  });

  it("labels nothing when there is only one journey", () => {
    list(0, vi.fn(), [JOURNEYS[0]]);
    // With no alternative there is no trade-off to explain, and calling a
    // lone result "Fastest" implies a comparison that was never made.
    expect(screen.queryByText("Fastest")).toBeNull();
    expect(screen.queryByText("Fewest changes")).toBeNull();
  });
});

describe("leg details", () => {
  it("shows each ride leg with its line, times and train", () => {
    list(0);
    const legs = document.querySelector("ol.legs")!;
    expect(within(legs as HTMLElement).getByText(/Andheri 09:00/)).toBeTruthy();
    expect(within(legs as HTMLElement).getByText(/train 12345/)).toBeTruthy();
  });

  it("counts intermediate stops and says 'stop' for one", () => {
    list(0);
    const legs = document.querySelector("ol.legs")!;
    expect(within(legs as HTMLElement).getByText("3 stops on the way")).toBeTruthy();
    expect(within(legs as HTMLElement).getByText("1 stop on the way")).toBeTruthy();
  });

  it("names the endpoints of a walk leg that starts at a coordinate", () => {
    const walkFirst: Journey = {
      ...JOURNEYS[0],
      legs: [
        { kind: "walk", from: {}, to: { stop_id: "ANDHERI" }, depart: "08:55:00",
          arrive: "09:00:00", seconds: 300, metres: 375 } as Leg,
        ...JOURNEYS[0].legs,
      ],
    };
    list(0, vi.fn(), [walkFirst, JOURNEYS[1]]);
    const legs = document.querySelector("ol.legs")!;
    // A walk from a dropped pin has no stop_id at its origin; "undefined →
    // Andheri" would be the silent failure.
    expect(within(legs as HTMLElement).getByText(/your location → Andheri/)).toBeTruthy();
  });
});

