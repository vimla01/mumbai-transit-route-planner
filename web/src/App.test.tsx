// @vitest-environment jsdom

import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

/* One end-to-end test of the wiring.
 *
 * searchStatus is unit-tested in lib/status.test.ts. That proves the rules
 * and nothing about whether App calls them -- a correct function nobody
 * invokes passes every unit test there is. This drives the real component
 * with a stubbed network and reads the live region, which is the only way to
 * see what a screen reader would actually have been told.
 */

vi.mock("./lib/pwa", () => ({
  isOnline: () => true,
  registerServiceWorker: () => {},
  watchConnectivity: () => () => {},
}));

const route = vi.fn();

vi.mock("./lib/api", async (importOriginal) => {
  const real = (await importOriginal()) as Record<string, unknown>;
  return {
    ...real,
    api: {
      stops: async () => ({
        count: 2,
        stops: [
          { id: "ANDHERI", name: "Andheri", lat: 19.119, lon: 72.846 },
          { id: "CSMT", name: "Csmt", lat: 18.94, lon: 72.835 },
        ],
      }),
      health: async () => ({ feed_version: "20260417", stops: 2, trips: 10, status: "ok" }),
      route: (...args: unknown[]) => route(...args),
    },
  };
});

const App = (await import("./App")).default;

/** Fills one endpoint by choosing from the listbox, as a user does. */
async function choose(fieldIndex: number, text: string) {
  const field = screen.getAllByRole("combobox")[fieldIndex];
  await userEvent.type(field, text);
  const listbox = await screen.findByRole("listbox");
  await userEvent.click(within(listbox).getAllByRole("option")[0]);
}

async function searchFor(noteFromServer: string | null, journeys: unknown[] = []) {
  route.mockResolvedValue({
    query: {}, count: journeys.length, journeys, stats: {},
    ...(noteFromServer ? { note: noteFromServer } : {}),
  });
  render(<App />);
  await screen.findByText(/20260417/);
  await choose(0, "And");
  await choose(1, "Csm");
  await userEvent.click(screen.getByRole("button", { name: /find journeys/i }));
  await waitFor(() => expect(route).toHaveBeenCalled());
}

beforeEach(() => route.mockReset());
afterEach(cleanup);

/** The live region's text, which is what gets announced. */
function announced(): string {
  const regions = screen.getAllByRole("status");
  return regions.map((r) => r.textContent ?? "").join(" ").trim();
}

describe("what a screen reader is told about a search", () => {
  it("announces why a search found nothing", async () => {
    const note = "no journey found; try a later departure, a different day, or a larger max_walk";
    await searchFor(note);

    // Before the fix this region held the empty string, so the user heard
    // "Searching" and then silence -- audibly identical to the search never
    // having happened, while everyone else could read the explanation.
    await waitFor(() => expect(announced()).toContain("no journey found"));
  });

  it("announces how many journeys were found", async () => {
    await searchFor(null, [
      { depart: "09:00:00", arrive: "09:48:00", seconds: 2880, transfers: 0, trips: 1,
        walk_seconds: 0, legs: [] },
    ]);
    await waitFor(() => expect(announced()).toContain("1 journey found"));
  });

  it("still shows the note on screen for everyone else", async () => {
    const note = "no journey found; try a later departure";
    await searchFor(note);
    // The visible note is a separate element; the fix must not have moved it
    // into the screen-reader-only span and taken it away from sighted users.
    await waitFor(() => {
      const visible = screen.getAllByText(/no journey found/).filter(
        (el) => !el.classList.contains("sr-only"),
      );
      expect(visible.length).toBeGreaterThan(0);
    });
  });
});
