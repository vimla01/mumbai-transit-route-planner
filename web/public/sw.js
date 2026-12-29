/* Lokal's service worker.
 *
 * Written by hand rather than generated, because what this file chooses to
 * cache is a product decision and not a build detail. Workbox would have made
 * those choices for me in a config file I could not defend line by line.
 *
 * THE RULE THAT SHAPES EVERYTHING HERE: a journey plan is advice about a
 * specific moment. Serving yesterday's plan from a cache would look like the
 * app working and would be wrong in a way the user cannot see -- the same
 * failure the pipeline refuses when it will not invent a timetable. So route
 * results are never cached, at any age, for any reason.
 *
 * What IS cached is the shell (so the app opens offline and can say so) and
 * the station list (so it opens with something in it).
 */

// Bump to retire every old cache. The name is the whole invalidation story:
// activate deletes anything that is not this.
const CACHE = "lokal-v1";

// The shell is cached at runtime rather than precached, because Vite
// content-hashes its filenames and a static list here would be stale the
// moment the app is rebuilt. The cost is that offline works from the second
// visit; the benefit is that there is no build step to keep in sync.
const SHELL = "/index.html";

self.addEventListener("install", (event) => {
  // Fetch the shell up front so a first visit that goes offline immediately
  // still has something to open. waitUntil keeps the worker alive for it.
  event.waitUntil(
    caches
      .open(CACHE)
      .then((c) => c.add(new Request(SHELL, { cache: "reload" })))
      // A failed precache must not fail the install: the worker is still
      // useful, it just has nothing cached yet.
      .catch(() => undefined)
      .then(() => self.skipWaiting()),
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) =>
        Promise.all(keys.filter((k) => k !== CACHE).map((k) => caches.delete(k))),
      )
      // Take over open tabs now rather than on the next navigation, so a
      // user who updates does not keep talking to the previous worker.
      .then(() => self.clients.claim()),
  );
});

self.addEventListener("message", (event) => {
  // The page asks for this when the user accepts an update.
  if (event.data === "skip-waiting") self.skipWaiting();
});

self.addEventListener("fetch", (event) => {
  const req = event.request;
  if (req.method !== "GET") return;

  const url = new URL(req.url);

  // CROSS-ORIGIN: map tiles, and nothing else. Left entirely alone.
  //
  // OpenStreetMap's tile usage policy prohibits offline use and bulk or
  // prefetch downloading of tiles from tile.openstreetmap.org. Caching them
  // here to make the map work offline would break that policy and get the
  // tile server to block the app, so tiles go straight to the network and
  // the browser's own HTTP cache handles them, which is what the policy asks
  // for. https://operations.osmfoundation.org/policies/tiles/
  if (url.origin !== self.location.origin) return;

  // NAVIGATION: network first, shell as the fallback. Network first so a
  // deployed update is picked up on the next load rather than after the
  // cache happens to expire.
  if (req.mode === "navigate") {
    event.respondWith(
      fetch(req)
        .then((res) => {
          const copy = res.clone();
          caches.open(CACHE).then((c) => c.put(SHELL, copy));
          return res;
        })
        .catch(() => caches.match(SHELL).then((r) => r ?? offlineResponse())),
    );
    return;
  }

  if (url.pathname.startsWith("/api/")) {
    event.respondWith(apiStrategy(url, req));
    return;
  }

  // STATIC ASSETS: cache first. Vite content-hashes these filenames, so a
  // given URL's contents never change -- which is exactly when cache-first
  // is safe, and it is what makes a cold offline start fast.
  event.respondWith(
    caches.match(req).then(
      (hit) =>
        hit ??
        fetch(req).then((res) => {
          if (res.ok && res.type === "basic") {
            const copy = res.clone();
            caches.open(CACHE).then((c) => c.put(req, copy));
          }
          return res;
        }),
    ),
  );
});

/** API requests, split by whether a stale answer would be a lie. */
function apiStrategy(url, req) {
  // /api/route is time-dependent advice and /api/health describes a server we
  // may not be talking to. Neither is ever served from a cache: the app is
  // built to say "I cannot reach the engine", which is true and useful, and a
  // stale journey is neither.
  if (!url.pathname.startsWith("/api/stops")) {
    return fetch(req);
  }

  // The station list is the one API answer that is safe to keep: it changes
  // when the feed is rebuilt, not by the minute, and having it offline lets
  // the app draw its search box and map instead of an error.
  return fetch(req)
    .then((res) => {
      if (res.ok) {
        const copy = res.clone();
        caches.open(CACHE).then((c) => c.put(req, copy));
      }
      return res;
    })
    .catch(() =>
      caches.match(req).then(
        (hit) =>
          hit ??
          new Response(JSON.stringify({ count: 0, stops: [] }), {
            status: 503,
            headers: { "content-type": "application/json" },
          }),
      ),
    );
}

function offlineResponse() {
  return new Response(
    "<!doctype html><meta charset=utf-8><title>Lokal — offline</title>" +
      "<p style='font:16px system-ui;padding:2rem'>Lokal has not been opened " +
      "online yet, so there is nothing stored to show. Reconnect and reload.",
    { status: 503, headers: { "content-type": "text/html; charset=utf-8" } },
  );
}
