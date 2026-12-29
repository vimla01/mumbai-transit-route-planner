/** Service worker registration, and the update handshake.
 *
 * Kept out of main.tsx so the policy -- when to register, what to do when a
 * new version is waiting -- is one readable thing rather than a side effect
 * buried in the bootstrap.
 */

/** Called when a new service worker is installed and waiting to take over. */
export type UpdateHandler = (applyUpdate: () => void) => void;

export function registerServiceWorker(onUpdate?: UpdateHandler): void {
  if (!("serviceWorker" in navigator)) return;

  // Only in a build. The dev server serves modules unbundled and a worker
  // caching them makes edits appear not to take, which costs more time than
  // it saves.
  if (import.meta.env.DEV) return;

  window.addEventListener("load", () => {
    navigator.serviceWorker
      .register("/sw.js")
      .then((reg) => {
        reg.addEventListener("updatefound", () => {
          const incoming = reg.installing;
          if (!incoming) return;
          incoming.addEventListener("statechange", () => {
            // "installed" with an existing controller means this is an
            // update rather than a first install -- the user already has a
            // working copy, so the new one waits until they accept it.
            if (incoming.state === "installed" && navigator.serviceWorker.controller) {
              onUpdate?.(() => incoming.postMessage("skip-waiting"));
            }
          });
        });
      })
      .catch(() => {
        // A failed registration is not worth bothering anyone about: the app
        // works, it just will not work offline.
      });
  });

  // When the new worker takes over, reload once so the page and the worker
  // are the same version. The guard matters because controllerchange also
  // fires on the very first registration, and reloading then would make the
  // first visit flicker for no reason.
  let reloading = false;
  navigator.serviceWorker.addEventListener("controllerchange", () => {
    if (reloading) return;
    reloading = true;
    window.location.reload();
  });
}

/** Is the browser online? Wrapped so components do not read navigator directly. */
export function isOnline(): boolean {
  return navigator.onLine;
}

/**
 * Subscribe to connectivity changes. Returns an unsubscribe function.
 *
 * `navigator.onLine` is only ever trustworthy when it says FALSE: the browser
 * knows it has no interface, so it cannot reach anything. True means "there
 * is a network", not "the internet works" -- a captive portal in a station
 * reports true. So this drives a "you are offline" message and nothing else;
 * whether the engine is reachable is still decided by trying it.
 */
export function watchConnectivity(onChange: (online: boolean) => void): () => void {
  const update = () => onChange(navigator.onLine);
  window.addEventListener("online", update);
  window.addEventListener("offline", update);
  return () => {
    window.removeEventListener("online", update);
    window.removeEventListener("offline", update);
  };
}
