import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { beforeEach, describe, expect, it, vi } from "vitest";

/* Tests for public/sw.js.
 *
 * The real file is loaded and run here rather than a copy of its rules,
 * because a copy would pass while the shipped worker did something else. It
 * is a classic worker script, not a module, so it is evaluated with a fake
 * `self` that records the handlers it registers.
 *
 * The claim being defended is the one that cannot be seen from outside: a
 * journey plan is advice about a moment, so /api/route must NEVER be served
 * or written from a cache. Everything else here is secondary.
 */

const SW_SOURCE = readFileSync(
  fileURLToPath(new URL("../../public/sw.js", import.meta.url)),
  "utf8",
);

const ORIGIN = "https://lokal.example";

interface Harness {
  fetchHandler: (e: FakeFetchEvent) => void;
  installHandler: (e: { waitUntil: (p: unknown) => void }) => void;
  activateHandler: (e: { waitUntil: (p: unknown) => void }) => void;
  cache: { put: ReturnType<typeof vi.fn>; match: ReturnType<typeof vi.fn>; add: ReturnType<typeof vi.fn> };
  deleted: string[];
  network: ReturnType<typeof vi.fn>;
}

interface FakeFetchEvent {
  request: Request;
  respondWith: (r: Promise<Response> | Response) => void;
  responded: boolean;
  result?: Promise<Response> | Response;
}

/** Evaluate sw.js against fakes and hand back what it registered. */
function load(opts: { networkFails?: boolean; cached?: Record<string, Response> } = {}): Harness {
  const handlers: Record<string, (e: never) => void> = {};
  const cached = opts.cached ?? {};

  const cache = {
    put: vi.fn((req: Request | string, res: Response) => {
      cached[typeof req === "string" ? req : req.url] = res;
      return Promise.resolve();
    }),
    match: vi.fn((req: Request | string) => {
      const key = typeof req === "string" ? req : req.url;
      return Promise.resolve(cached[key] ?? cached[new URL(key, ORIGIN).pathname]);
    }),
    add: vi.fn(() => Promise.resolve()),
  };

  const deleted: string[] = [];
  const caches = {
    open: vi.fn(() => Promise.resolve(cache)),
    match: cache.match,
    keys: vi.fn(() => Promise.resolve(["lokal-v0", "lokal-v1"])),
    delete: vi.fn((k: string) => {
      deleted.push(k);
      return Promise.resolve(true);
    }),
  };

  const network = vi.fn(() =>
    opts.networkFails
      ? Promise.reject(new TypeError("Failed to fetch"))
      : Promise.resolve(new Response("from network", { status: 200 })),
  );

  const self = {
    addEventListener: (name: string, fn: (e: never) => void) => {
      handlers[name] = fn;
    },
    location: { origin: ORIGIN },
    skipWaiting: vi.fn(() => Promise.resolve()),
    clients: { claim: vi.fn(() => Promise.resolve()) },
  };

  // eslint-disable-next-line @typescript-eslint/no-implied-eval
  new Function("self", "caches", "fetch", SW_SOURCE)(self, caches, network);

  return {
    fetchHandler: handlers.fetch as (e: FakeFetchEvent) => void,
    installHandler: handlers.install as never,
    activateHandler: handlers.activate as never,
    cache,
    deleted,
    network,
  };
}

function fire(h: Harness, url: string, init: { mode?: string } = {}): FakeFetchEvent {
  const request = new Request(url);
  // Request.mode is read-only and always "cors" when constructed this way,
  // so navigation has to be faked explicitly.
  if (init.mode) Object.defineProperty(request, "mode", { value: init.mode });
  const event: FakeFetchEvent = {
    request,
    responded: false,
    respondWith(r) {
      this.responded = true;
      this.result = r;
    },
  };
  h.fetchHandler(event);
  return event;
}

let h: Harness;
beforeEach(() => {
  h = load();
});

describe("journey plans are never cached", () => {
  it("passes /api/route straight to the network", async () => {
    const e = fire(h, `${ORIGIN}/api/route?from=ANDHERI&to=CSMT&depart=09:00`);
    expect(e.responded).toBe(true);
    await e.result;
    expect(h.network).toHaveBeenCalledOnce();
    // The whole point: nothing about this response is kept.
    expect(h.cache.put).not.toHaveBeenCalled();
  });

  it("never serves a stored plan even when one somehow exists", async () => {
    const url = `${ORIGIN}/api/route?from=ANDHERI&to=CSMT&depart=09:00`;
    const stale = new Response("yesterday's answer");
    h = load({ cached: { [url]: stale } });
    const e = fire(h, url);
    const res = await e.result;
    expect(res).not.toBe(stale);
    expect(await (res as Response).text()).toBe("from network");
  });

  it("fails rather than inventing an answer when offline", async () => {
    h = load({ networkFails: true });
    const e = fire(h, `${ORIGIN}/api/route?from=A&to=B&depart=09:00`);
    // The app turns this rejection into "cannot reach the engine", which is
    // true. A cached journey would have been a confident lie.
    await expect(e.result).rejects.toThrow();
  });

  it("does not cache /api/health either", async () => {
    const e = fire(h, `${ORIGIN}/api/health`);
    await e.result;
    expect(h.cache.put).not.toHaveBeenCalled();
  });
});

describe("the station list is kept, because it is not time-dependent", () => {
  it("caches a successful response", async () => {
    await fire(h, `${ORIGIN}/api/stops`).result;
    expect(h.cache.put).toHaveBeenCalledOnce();
  });

  it("falls back to the cached list when the network is gone", async () => {
    const url = `${ORIGIN}/api/stops`;
    h = load({ networkFails: true, cached: { [url]: new Response('{"count":191}') } });
    const res = (await fire(h, url).result) as Response;
    expect(await res.text()).toBe('{"count":191}');
  });

  it("answers with an empty list and a 503 when there is no cache either", async () => {
    h = load({ networkFails: true });
    const res = (await fire(h, `${ORIGIN}/api/stops`).result) as Response;
    expect(res.status).toBe(503);
    expect(await res.json()).toEqual({ count: 0, stops: [] });
  });
});

describe("map tiles are left entirely alone", () => {
  it("does not handle a cross-origin tile request at all", () => {
    // OpenStreetMap's tile policy prohibits offline and prefetch use, so the
    // worker must not intercept tiles -- not even to read-through cache
    // them. Not calling respondWith leaves the browser to do it.
    const e = fire(h, "https://tile.openstreetmap.org/12/2410/1588.png");
    expect(e.responded).toBe(false);
    expect(h.cache.put).not.toHaveBeenCalled();
  });
});

describe("the app shell", () => {
  it("serves a navigation from the network and keeps a copy", async () => {
    const e = fire(h, `${ORIGIN}/`, { mode: "navigate" });
    await e.result;
    expect(h.network).toHaveBeenCalledOnce();
    expect(h.cache.put).toHaveBeenCalled();
  });

  it("prefers the network even when a shell is cached", async () => {
    // Network-first, not cache-first. With cache-first a deployed update is
    // never picked up: the worker keeps answering navigations from the copy
    // it already has, and the user stays on an old build indefinitely.
    h = load({ cached: { "/index.html": new Response("<html>stale shell") } });
    const res = (await fire(h, `${ORIGIN}/`, { mode: "navigate" }).result) as Response;
    expect(await res.text()).toBe("from network");
    expect(h.network).toHaveBeenCalledOnce();
  });

  it("falls back to the cached shell when offline", async () => {
    h = load({
      networkFails: true,
      cached: { "/index.html": new Response("<html>cached shell", { status: 200 }) },
    });
    const res = (await fire(h, `${ORIGIN}/journey`, { mode: "navigate" }).result) as Response;
    expect(await res.text()).toContain("cached shell");
  });

  it("explains itself when offline with nothing stored", async () => {
    h = load({ networkFails: true });
    const res = (await fire(h, `${ORIGIN}/`, { mode: "navigate" }).result) as Response;
    expect(res.status).toBe(503);
    expect(await res.text()).toContain("Reconnect");
  });

  it("serves hashed assets cache-first", async () => {
    const url = `${ORIGIN}/assets/index-abc123.js`;
    h = load({ cached: { [url]: new Response("cached asset") } });
    const res = (await fire(h, url).result) as Response;
    expect(await res.text()).toBe("cached asset");
    expect(h.network).not.toHaveBeenCalled();
  });
});

describe("lifecycle", () => {
  it("ignores anything that is not a GET", () => {
    const request = new Request(`${ORIGIN}/api/stops`, { method: "POST" });
    const e: FakeFetchEvent = {
      request,
      responded: false,
      respondWith() {
        this.responded = true;
      },
    };
    h.fetchHandler(e);
    expect(e.responded).toBe(false);
  });

  it("deletes every cache that is not the current one", async () => {
    const waits: unknown[] = [];
    h.activateHandler({ waitUntil: (p) => waits.push(p) });
    await Promise.all(waits);
    expect(h.deleted).toEqual(["lokal-v0"]);
  });
});
