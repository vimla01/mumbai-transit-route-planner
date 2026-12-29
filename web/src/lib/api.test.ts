import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, feedWarning } from "./api";

/* The client is thin, but two of its decisions are load-bearing and silent
 * when wrong: which query parameters get sent, and which failures are turned
 * into which kind of error. Both are invisible in a screenshot.
 */

let calls: Array<{ url: string; init?: RequestInit }>;

/** A fetch stub that records what was asked for and answers with `reply`. */
function stubFetch(reply: () => Promise<Response> | Response) {
  calls = [];
  const fn = vi.fn((url: string, init?: RequestInit) => {
    calls.push({ url: String(url), init });
    return Promise.resolve(reply());
  });
  vi.stubGlobal("fetch", fn);
  return fn;
}

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "content-type": "application/json" },
  });
}

/** The query string of the single request that was made. */
function query(): URLSearchParams {
  expect(calls).toHaveLength(1);
  return new URLSearchParams(calls[0].url.split("?")[1] ?? "");
}

const OK_ROUTE = { query: {}, count: 0, journeys: [], stats: {} };
const BASE_PARAMS = { from: "ANDHERI", to: "CSMT", depart: "09:00", day: "weekday" };

beforeEach(() => stubFetch(() => json(OK_ROUTE)));
afterEach(() => vi.unstubAllGlobals());

describe("route: which parameters are sent", () => {
  it("always sends the four required ones", async () => {
    await api.route(BASE_PARAMS);
    const q = query();
    expect(q.get("from")).toBe("ANDHERI");
    expect(q.get("to")).toBe("CSMT");
    expect(q.get("depart")).toBe("09:00");
    expect(q.get("day")).toBe("weekday");
  });

  it("omits the optional ones when they are not given", async () => {
    await api.route(BASE_PARAMS);
    const q = query();
    expect(q.has("max_walk")).toBe(false);
    expect(q.has("max_transfer_walk")).toBe(false);
  });

  it("sends max_walk when given", async () => {
    await api.route({ ...BASE_PARAMS, maxWalk: 1500 });
    expect(query().get("max_walk")).toBe("1500");
  });

  it("sends a walking budget of 0, because 0 means 'no limit'", async () => {
    // THE ONE THAT MATTERS. `if (params.maxTransferWalk)` would drop this,
    // and the engine would quietly apply its 2 km default instead -- so the
    // user picks "No limit" in the UI and silently gets the opposite.
    await api.route({ ...BASE_PARAMS, maxTransferWalk: 0 });
    expect(query().get("max_transfer_walk")).toBe("0");
  });

  it("sends each of the budgets the UI offers", async () => {
    for (const v of [1000, 2000, 3000, 0]) {
      stubFetch(() => json(OK_ROUTE));
      await api.route({ ...BASE_PARAMS, maxTransferWalk: v });
      expect(query().get("max_transfer_walk")).toBe(String(v));
    }
  });

  it("hits /route under the API base", async () => {
    await api.route(BASE_PARAMS);
    expect(calls[0].url.startsWith("/api/route?")).toBe(true);
  });

  it("encodes a station name containing a space", async () => {
    await api.route({ ...BASE_PARAMS, from: "MARINE LINES" });
    expect(calls[0].url).not.toContain("MARINE LINES");
    expect(query().get("from")).toBe("MARINE LINES");
  });

  it("passes the abort signal through to fetch", async () => {
    const ac = new AbortController();
    await api.route(BASE_PARAMS, ac.signal);
    expect(calls[0].init?.signal).toBe(ac.signal);
  });
});

describe("health and stops", () => {
  it("ask for the right paths", async () => {
    await api.health();
    expect(calls[0].url).toBe("/api/health");

    stubFetch(() => json({ count: 0, stops: [] }));
    await api.stops();
    expect(calls[0].url).toBe("/api/stops");
  });

  it("return the decoded body", async () => {
    stubFetch(() => json({ status: "ok", stops: 191 }));
    await expect(api.health()).resolves.toMatchObject({ stops: 191 });
  });
});

describe("how failures are reported", () => {
  it("turns a structured error body into an ApiError", async () => {
    stubFetch(() =>
      json(
        {
          error: {
            code: "invalid_parameter",
            message: "max_transfer_walk must be metres between 0 and 10000",
            field: "max_transfer_walk",
            request_id: "req-123",
          },
        },
        400,
      ),
    );
    const err = await api.route(BASE_PARAMS).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.code).toBe("invalid_parameter");
    expect(err.field).toBe("max_transfer_walk");
    // The request id is also in the server log; it is what makes a user's
    // report traceable, so losing it here would be quietly expensive.
    expect(err.requestId).toBe("req-123");
    expect(err.message).toContain("between 0 and 10000");
  });

  it("falls back to the status when the body carries no message", async () => {
    stubFetch(() => json({ error: { code: "internal" } }, 500));
    const err = await api.route(BASE_PARAMS).catch((e) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err.message).toContain("500");
  });

  it("reports a plain error when a failure body is not JSON", async () => {
    stubFetch(() => new Response("<html>502 Bad Gateway</html>", { status: 502 }));
    const err = await api.route(BASE_PARAMS).catch((e) => e);
    expect(err).not.toBeInstanceOf(ApiError);
    expect(err.message).toContain("502");
    // Reads as a sentence, not a bare status code: this one is shown to a
    // user, who cannot be expected to know what "502" on its own means.
    expect(err.message).toMatch(/failed/i);
  });

  it("explains an unreachable engine instead of showing 'Failed to fetch'", async () => {
    stubFetch(() => {
      throw new TypeError("Failed to fetch");
    });
    const err = await api.route(BASE_PARAMS).catch((e) => e);
    expect(err.message).toContain("make serve");
  });

  it("rethrows an abort unchanged rather than calling it unreachable", async () => {
    // App.tsx checks `e.name === "AbortError"` to stay silent when a search
    // is superseded by a newer one. If this were rewrapped as a generic
    // Error, every keystroke-triggered re-search would flash "Cannot reach
    // the routing engine" at the user.
    stubFetch(() => {
      const e = new Error("aborted");
      e.name = "AbortError";
      throw e;
    });
    const err = await api.route(BASE_PARAMS).catch((e) => e);
    expect(err.name).toBe("AbortError");
    expect(err.message).not.toContain("make serve");
  });
});

describe("ApiError", () => {
  it("is an Error, so `instanceof Error` handling still works", () => {
    const e = new ApiError({ code: "x", message: "boom" }, 400);
    expect(e).toBeInstanceOf(Error);
    expect(e.name).toBe("ApiError");
    expect(e.message).toBe("boom");
  });

  it("leaves the optional fields undefined rather than empty strings", () => {
    const e = new ApiError({ code: "x", message: "boom" }, 400);
    expect(e.field).toBeUndefined();
    expect(e.requestId).toBeUndefined();
  });
});

describe("feedWarning", () => {
  const base = {
    status: "ok",
    feed_version: "20260417",
    stops: 191,
    trips: 3954,
    raptor_routes: 387,
    walk_nodes: 1,
    walk_edges: 1,
  };

  it("says nothing about a current timetable", () => {
    expect(feedWarning({ ...base, feed_status: "current", feed_days_remaining: 300 })).toBeNull();
  });

  it("says nothing when the feed declared no window", () => {
    // Most third-party feeds have no dates. Warning about them would be
    // noise, and noise is what teaches people to ignore the real banner.
    expect(feedWarning({ ...base, feed_status: "unknown" })).toBeNull();
    expect(feedWarning({ ...base })).toBeNull();
  });

  it("is null when health has not loaded", () => {
    expect(feedWarning(null)).toBeNull();
  });

  it("names the date an expired timetable ran out", () => {
    const msg = feedWarning({
      ...base,
      feed_status: "expired",
      feed_end_date: "2027-04-17",
      feed_days_remaining: -5,
    });
    expect(msg).toContain("expired on 2027-04-17");
    // It must not claim the app is broken: the journeys are still correctly
    // computed, they are just computed from old data.
    expect(msg).toContain("still planned");
  });

  it("counts down when the timetable is nearly out", () => {
    expect(
      feedWarning({
        ...base,
        feed_status: "expiring_soon",
        feed_end_date: "2027-04-17",
        feed_days_remaining: 3,
      }),
    ).toContain("in 3 days");
  });

  it("uses the singular with one day left", () => {
    expect(
      feedWarning({
        ...base,
        feed_status: "expiring_soon",
        feed_end_date: "2027-04-17",
        feed_days_remaining: 1,
      }),
    ).toContain("in 1 day.");
  });

  it("still warns when the day count is missing", () => {
    const msg = feedWarning({
      ...base,
      feed_status: "expiring_soon",
      feed_end_date: "2027-04-17",
    });
    expect(msg).toContain("2027-04-17");
    expect(msg).not.toContain("undefined");
  });

  it("warns about a feed that has not started yet", () => {
    expect(
      feedWarning({ ...base, feed_status: "not_yet_started", feed_end_date: "2028-01-01" }),
    ).toContain("not running yet");
  });

  it("never prints a bare undefined when the end date is missing", () => {
    for (const st of ["expired", "expiring_soon", "not_yet_started"]) {
      expect(feedWarning({ ...base, feed_status: st })).not.toContain("undefined");
    }
  });
});
