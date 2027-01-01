import { useCallback, useEffect, useRef, useState } from "react";
import type { Health, Journey, Stop } from "./lib/api";
import { ApiError, api, feedWarning } from "./lib/api";
import { MapView, type PickTarget } from "./components/MapView";
import { SearchPanel, type EndpointValue } from "./components/SearchPanel";
import { JourneyList } from "./components/JourneyList";
import { stopLabel } from "./lib/format";
import { isOnline, registerServiceWorker, watchConnectivity } from "./lib/pwa";
import { searchStatus } from "./lib/status";

export default function App() {
  const [stops, setStops] = useState<Stop[]>([]);
  const [health, setHealth] = useState<Health | null>(null);
  // A timetable past its end date still answers, and the answers look exactly
  // like good ones. This is the only thing in the UI that says otherwise.
  const feedNote = feedWarning(health);
  const [loadError, setLoadError] = useState<string | null>(null);

  const [from, setFrom] = useState<EndpointValue | null>(null);
  const [to, setTo] = useState<EndpointValue | null>(null);
  const [depart, setDepart] = useState("09:00");
  const [day, setDay] = useState("weekday");
  // Metres. Mirrors the engine's own default so the first search from the UI
  // and the first search from curl return the same thing.
  const [maxTransferWalk, setMaxTransferWalk] = useState(2000);
  const [picking, setPicking] = useState<PickTarget>(null);

  const [journeys, setJourneys] = useState<Journey[]>([]);
  const [selected, setSelected] = useState(0);
  const [note, setNote] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const [online, setOnline] = useState(isOnline);
  const [applyUpdate, setApplyUpdate] = useState<(() => void) | null>(null);

  // One in-flight search at a time: a slow earlier request must not overwrite
  // the results of a later one.
  const inFlight = useRef<AbortController | null>(null);

  useEffect(() => {
    // setState with a function argument would CALL it, so the updater has to
    // return the callback rather than be it.
    registerServiceWorker((apply) => setApplyUpdate(() => apply));
    return watchConnectivity(setOnline);
  }, []);

  useEffect(() => {
    const ac = new AbortController();
    Promise.all([api.stops(ac.signal), api.health(ac.signal)])
      .then(([s, h]) => {
        setStops(s.stops);
        setHealth(h);
      })
      .catch((err: Error) => {
        if (err.name !== "AbortError") setLoadError(err.message);
      });
    return () => ac.abort();
  }, []);

  const search = useCallback(async () => {
    if (!from || !to) return;
    inFlight.current?.abort();
    const ac = new AbortController();
    inFlight.current = ac;

    setBusy(true);
    setError(null);
    setNote(null);
    try {
      const res = await api.route(
        { from: from.value, to: to.value, depart, day, maxTransferWalk },
        ac.signal,
      );
      setJourneys(res.journeys);
      setSelected(0);
      setNote(res.note ?? null);
    } catch (err) {
      const e = err as Error;
      if (e.name === "AbortError") return;
      setJourneys([]);
      setError(e instanceof ApiError ? describe(e) : e.message);
    } finally {
      if (inFlight.current === ac) setBusy(false);
    }
  }, [from, to, depart, day, maxTransferWalk]);

  const setEndpoint = useCallback((which: "from" | "to", v: EndpointValue | null) => {
    (which === "from" ? setFrom : setTo)(v);
  }, []);

  const handlePick = useCallback(
    (point: { lat: number; lng: number }) => {
      if (!picking) return;
      const v: EndpointValue = {
        value: `${point.lat.toFixed(5)},${point.lng.toFixed(5)}`,
        label: `${point.lat.toFixed(4)}, ${point.lng.toFixed(4)}`,
      };
      (picking === "from" ? setFrom : setTo)(v);
      setPicking(null);
    },
    [picking],
  );

  const handlePickStop = useCallback(
    (s: Stop) => {
      // Clicking a station while a field is waiting fills that field;
      // otherwise it fills whichever end is still empty, which is what people
      // expect when they click two stations in a row.
      const target: PickTarget = picking ?? (!from ? "from" : !to ? "to" : null);
      if (!target) return;
      const v = { value: s.id, label: stopLabel(s.id) };
      (target === "from" ? setFrom : setTo)(v);
      setPicking(null);
    },
    [picking, from, to],
  );

  const swap = useCallback(() => {
    setFrom(to);
    setTo(from);
  }, [from, to]);

  const current = journeys[selected] ?? null;

  return (
    <div className="app">
      <aside className="sidebar">
        <header className="brand">
          <h1>Lokal</h1>
          <p>Mumbai suburban rail, routed from scratch.</p>
        </header>

        {loadError ? (
          <div className="error">
            <strong>Cannot reach the engine.</strong>
            <p>{loadError}</p>
            <p className="hint">
              Start it with <code>make serve</code>, then reload.
            </p>
          </div>
        ) : (
          <SearchPanel
            stops={stops}
            from={from}
            to={to}
            depart={depart}
            day={day}
            maxTransferWalk={maxTransferWalk}
            picking={picking}
            busy={busy}
            onChangeEndpoint={setEndpoint}
            onPickOnMap={setPicking}
            onChangeDepart={setDepart}
            onChangeDay={setDay}
            onChangeMaxTransferWalk={setMaxTransferWalk}
            onSwap={swap}
            onSubmit={search}
          />
        )}

        {feedNote && (
          <p className="hint stale" role="status">
            {feedNote}
          </p>
        )}
        {!online && (
          <p className="hint offline">
            You are offline. Stations and the map are from the last time this
            was open; planning a journey needs the engine, because a saved
            answer would be about a time that has passed.
          </p>
        )}

        {applyUpdate && (
          <p className="hint update">
            A new version is ready.{" "}
            <button type="button" className="linklike" onClick={applyUpdate}>
              Reload to update
            </button>
          </p>
        )}

        {picking && (
          <p className="hint picking">
            Click the map or a station to set <strong>{picking}</strong>.
          </p>
        )}
        {/* role="alert" because a search failure is the one message that must
            interrupt. Without it the button says "Find journeys" again and
            nothing else happens, which a screen reader user cannot tell apart
            from the search having worked. */}
        {error && (
          <div className="error" role="alert">
            {error}
          </div>
        )}
        {/* Shown whether or not there are journeys: the walking-budget note
            arrives WITH results, explaining why they break the budget. */}
        {note && <p className="hint">{note}</p>}

        {/* The result, announced politely. Journeys appearing in the sidebar
            is a visual event; this is the only thing that makes it an audible
            one. Kept out of the alert above so it never interrupts.

            A search that finds NOTHING is a result too. The note explaining
            why renders above in a plain <p> with no role, so searchStatus
            reads it out here -- otherwise "no journey found" was silence. */}
        <span className="sr-only" role="status" aria-live="polite">
          {searchStatus(busy, journeys.length, note)}
        </span>

        {journeys.length > 0 && (
          <JourneyList journeys={journeys} selected={selected} onSelect={setSelected} />
        )}

        <footer className="meta">
          {health && (
            <p>
              Feed {health.feed_version} · {health.stops} stations ·{" "}
              {health.trips.toLocaleString()} trains
            </p>
          )}
          <p>
            Unofficial and unaffiliated. Schedule data only — no live running
            information. Map ©{" "}
            <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a>{" "}
            contributors.
          </p>
        </footer>
      </aside>

      <main className="map-pane">
        <MapView
          stops={stops}
          journey={current}
          from={pointOf(from, stops)}
          to={pointOf(to, stops)}
          picking={picking}
          onPick={handlePick}
          onPickStop={handlePickStop}
        />
      </main>
    </div>
  );
}

/** Turns an endpoint back into a coordinate so the map can pin it. */
function pointOf(v: EndpointValue | null, stops: Stop[]): { lat: number; lng: number } | null {
  if (!v) return null;
  if (v.value.includes(",")) {
    const [lat, lng] = v.value.split(",").map(Number);
    return Number.isFinite(lat) && Number.isFinite(lng) ? { lat, lng } : null;
  }
  const s = stops.find((x) => x.id === v.value);
  return s ? { lat: s.lat, lng: s.lon } : null;
}

/** Turns the engine's error codes into something a person can act on. */
function describe(e: ApiError): string {
  switch (e.code) {
    case "outside_coverage":
      return "That point is too far from any walkable street in the map data. Try somewhere closer to a road.";
    case "unknown_stop":
      return "No station by that name. Pick one from the list.";
    case "timeout":
      return "The search took too long. Try again.";
    default:
      return e.message;
  }
}
