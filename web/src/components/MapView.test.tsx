// @vitest-environment jsdom

import { cleanup, render, screen } from "@testing-library/react";
import L from "leaflet";
import { afterEach, describe, expect, it, vi } from "vitest";
import { MapView, legTooltip } from "./MapView";
import type { Leg, Stop } from "../lib/api";

/* Tests for the map container's accessibility and its tooltip text.
 *
 * Leaflet owns the pixels and there is no point asserting against them under
 * jsdom, which does no layout. What IS worth holding shut is the container's
 * contract with assistive technology -- Leaflet puts tabindex="0" on it, so a
 * keyboard user lands there whether or not anyone planned for it -- and
 * legTooltip, which is pure string logic with branches a rendered map will
 * never show you are wrong.
 */

function map(over: Partial<Parameters<typeof MapView>[0]> = {}) {
  return render(
    <MapView
      stops={[]}
      journey={null}
      from={null}
      to={null}
      picking={null}
      onPick={vi.fn()}
      onPickStop={vi.fn()}
      {...over}
    />,
  );
}

afterEach(cleanup);

describe("the map container's contract with assistive technology", () => {
  it("has a role, so its label is not thrown away", () => {
    map();
    // The bug this exists for: the container carried aria-label and no role.
    // A bare <div> is role=generic, and ARIA does not support aria-label
    // there -- so the name was computed by nobody and announced by nobody.
    const region = screen.getByRole("region", { name: "Journey map" });
    expect(region.classList.contains("map")).toBe(true);
  });

  it("is reachable by keyboard, which is why the name matters", () => {
    const { container } = map();
    const el = container.querySelector(".map") as HTMLElement;
    // Leaflet sets this itself. A focusable element with no accessible name
    // and no role is WCAG 4.1.2; this test records WHY the role is required
    // rather than leaving it to look like decoration someone may remove.
    expect(el.tabIndex).toBe(0);
  });

  it("shows a crosshair only while a field is waiting for a click", () => {
    const { container, rerender } = map();
    const el = container.querySelector(".map") as HTMLElement;
    expect(el.style.cursor).toBe("");
    rerender(
      <MapView stops={[]} journey={null} from={null} to={null}
        picking="from" onPick={vi.fn()} onPickStop={vi.fn()} />,
    );
    expect(el.style.cursor).toBe("crosshair");
  });
});

describe("redrawing the stations", () => {
  it("does not rebuild every marker when a pick changes the handler", () => {
    const stops: Stop[] = Array.from({ length: 5 }, (_, i) => ({
      id: `S${i}`, name: `S${i}`, lat: 19 + i * 0.01, lon: 72.8,
    }));
    const spy = vi.spyOn(L, "circleMarker");
    const shared = { stops, journey: null, from: null, to: null, onPick: vi.fn() };

    const { rerender } = render(<MapView {...shared} picking={null} onPickStop={vi.fn()} />);
    expect(spy.mock.calls.length).toBe(stops.length);

    // App rebuilds onPickStop whenever picking/from/to change, so its identity
    // changes on every single pick. While it was a dependency of the station
    // effect, that cleared and recreated all 191 real markers each time.
    rerender(<MapView {...shared} picking="from" onPickStop={vi.fn()} />);
    expect(spy.mock.calls.length).toBe(stops.length);

    spy.mockRestore();
  });
});

function ride(over: Partial<Leg> = {}): Leg {
  return {
    kind: "ride",
    from: { stop_id: "ANDHERI", lat: 19.1, lon: 72.8 },
    to: { stop_id: "DADAR", lat: 19.0, lon: 72.8 },
    depart: "09:00:00",
    arrive: "09:25:00",
    seconds: 1500,
    line: "W",
    ...over,
  } as Leg;
}

describe("legTooltip", () => {
  it("names the line, the class and the train for a suburban leg", () => {
    expect(legTooltip(ride({ service_class: "fast", train_number: "12345" }))).toBe(
      "Western fast 12345 · 09:00–09:25",
    );
  });

  it("falls back to the trip id only when there is no train number", () => {
    // A trip_id is an internal identifier. It is better than nothing, and
    // worse than a train number, so it must never win when both exist.
    expect(legTooltip(ride({ service_class: "slow", trip_id: "W-44" }))).toContain("slow W-44");
    expect(
      legTooltip(ride({ service_class: "slow", train_number: "999", trip_id: "W-44" })),
    ).not.toContain("W-44");
  });

  it("gives a metro leg its headsign instead of an internal id", () => {
    // The whole reason metro is special-cased: it has no train number, and
    // showing "MM3WD-44" to a traveller tells them nothing. The headsign is
    // what the station signage actually says.
    const t = legTooltip(ride({ mode: "metro", line: "U", headsign: "Aarey", trip_id: "MM3WD-44" }));
    expect(t).toContain("towards Aarey");
    expect(t).not.toContain("MM3WD-44");
  });

  it("says plain 'metro' when a metro leg has no headsign", () => {
    expect(legTooltip(ride({ mode: "metro", line: "U", trip_id: "MM3WD-44" }))).toContain("metro");
  });

  it("leads a walk leg with its duration, which every walk leg has", () => {
    // Transfer walks come from footpaths, which the engine stores as seconds
    // and not metres -- so leading with distance left the longest walk in a
    // journey with an empty tooltip.
    expect(legTooltip({ kind: "walk", depart: "09:25:00", arrive: "09:30:00", seconds: 300 } as Leg))
      .toBe("Walk · 09:25–09:30");
  });

  it("adds the distance to a walk leg that has one", () => {
    const t = legTooltip({
      kind: "walk", depart: "09:25:00", arrive: "09:30:00", seconds: 300, metres: 375,
    } as Leg);
    expect(t).toContain("375 m");
  });

  it("leaves no double spaces when a field is missing", () => {
    // The collapse-and-trim at the end of legTooltip. Without it an absent
    // service_class renders "Western  · 09:00–09:25".
    expect(legTooltip(ride({}))).not.toMatch(/ {2}/);
    expect(legTooltip(ride({}))).toBe("Western · 09:00–09:25");
  });
});
